package conversations

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func cloudRead(ref, retrieved string, modified *string) ConversationFileRead {
	return ConversationFileRead{Ref: ref, Source: "Team Drive", ModifiedAt: modified, RetrievedAt: retrieved}
}

func (c citationEnv) fileReads(conv Conversation) []ConversationFileRead {
	c.t.Helper()
	return decode[ConversationFileReads](c.t, c.owner.expect(http.StatusOK, http.MethodGet, path(c.ws, fmt.Sprintf("/%d/file-reads", conv.ID)), nil)).Reads
}

func (c citationEnv) storedReads(conv Conversation) int {
	c.t.Helper()
	var n int
	if err := c.db.QueryRow(`SELECT count(*) FROM conversation_file_reads WHERE conversation_id = ?`, conv.ID).Scan(&n); err != nil {
		c.t.Fatal(err)
	}
	return n
}

func TestTheOwnerSeesTheCloudFilesTheConversationRead(t *testing.T) {
	c := newCitationEnv(t)
	current := c.owner.create(c.ws, nil)
	modified := "2026-03-04T05:06:07.000Z"
	p := Principal{Conversation: current.ID, Workspace: current.WorkspaceID, User: c.owner.id}
	if marked, err := MarkOwnerOnly(t.Context(), c.db, p, cloudRead("drive:7:a", "2026-03-05T00:00:00.000Z", &modified)); err != nil || !marked {
		t.Fatalf("mark = %v, %v", marked, err)
	}
	if marked, err := MarkOwnerOnly(t.Context(), c.db, p, cloudRead("drive:7:b", "2026-03-06T00:00:00.000Z", nil), cloudRead("drive:7:a", "2026-03-07T00:00:00.000Z", &modified)); err != nil || !marked {
		t.Fatalf("mark = %v, %v", marked, err)
	}
	got := c.fileReads(current)
	if len(got) != 2 || got[0].Ref != "drive:7:a" || got[0].RetrievedAt != "2026-03-07T00:00:00.000Z" || got[0].ModifiedAt == nil || *got[0].ModifiedAt != modified ||
		got[1].Ref != "drive:7:b" || got[1].ModifiedAt != nil || got[1].Source != "Team Drive" {
		t.Fatalf("reads = %+v", got)
	}
	raw := c.owner.expect(http.StatusOK, http.MethodGet, path(c.ws, fmt.Sprintf("/%d/file-reads", current.ID)), nil)
	if raw.Header().Get("Cache-Control") != "no-store" || !strings.Contains(raw.Body.String(), `"modified_at":null`) {
		t.Fatalf("reply = %v %s", raw.Header(), raw.Body.String())
	}
}

func TestNoOneButTheOwnerSeesTheCloudFilesAConversationRead(t *testing.T) {
	c := newCitationEnv(t)
	viewer := c.invite(c.owner, c.ws, "viewer@example.com")
	outsider := c.invite(c.owner, c.ws, "outsider@example.com")
	current := c.owner.create(c.ws, nil)
	c.mark(current)
	if _, err := c.db.Exec(`INSERT INTO conversation_file_reads (conversation_id, ref, source, retrieved_at) VALUES (?, 'drive:7:secret', 'Team Drive', '2026-03-05T00:00:00.000Z')`, current.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.Exec(`UPDATE conversations SET owner_only_content = 0 WHERE id = ?`, current.ID); err != nil {
		t.Fatal(err)
	}
	c.addViewer(current, viewer)
	reads := path(c.ws, fmt.Sprintf("/%d/file-reads", current.ID))
	for who, tc := range map[string]struct {
		as     *client
		status int
		code   string
	}{"the viewer": {viewer, http.StatusForbidden, "conversation_read_only"}, "another member": {outsider, http.StatusNotFound, "conversation_not_found"}} {
		rec := tc.as.expect(tc.status, http.MethodGet, reads, nil)
		if got := decode[apiError](t, rec).Code; got != tc.code || strings.Contains(rec.Body.String(), "drive:7") {
			t.Fatalf("%s: %s", who, rec.Body.String())
		}
	}
	other := c.owner.create(c.ws, nil)
	if got := c.fileReads(other); len(got) != 0 {
		t.Fatalf("another conversation shows the reads: %+v", got)
	}
}

func TestNoReadIsRecordedWhenTheMarkIsRefused(t *testing.T) {
	c := newCitationEnv(t)
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	current := c.owner.create(c.ws, nil)
	c.addViewer(current, reader)
	if marked, err := MarkOwnerOnly(t.Context(), c.db, Principal{Conversation: current.ID, Workspace: current.WorkspaceID, User: c.owner.id}, cloudRead("drive:7:a", "2026-03-05T00:00:00.000Z", nil)); err != nil || marked {
		t.Fatalf("mark = %v, %v", marked, err)
	}
	if n := c.storedReads(current); n != 0 {
		t.Fatalf("%d reads recorded for a conversation others can read", n)
	}
}

func TestAReadThatCannotBeRecordedLeavesTheConversationUnmarked(t *testing.T) {
	c := newCitationEnv(t)
	current := c.owner.create(c.ws, nil)
	bad := ConversationFileRead{Ref: "drive:7:a", Source: "", RetrievedAt: "2026-03-05T00:00:00.000Z"}
	if _, err := MarkOwnerOnly(t.Context(), c.db, Principal{Conversation: current.ID, Workspace: current.WorkspaceID, User: c.owner.id}, bad); err == nil {
		t.Fatal("a read the table refuses was accepted")
	}
	var marked bool
	if err := c.db.QueryRow(`SELECT owner_only_content = 1 FROM conversations WHERE id = ?`, current.ID).Scan(&marked); err != nil || marked {
		t.Fatalf("marked = %v, %v: the mark committed without its reads", marked, err)
	}
}

func TestAConversationKeepsAtMostItsNewestReads(t *testing.T) {
	c := newCitationEnv(t)
	current := c.owner.create(c.ws, nil)
	p := Principal{Conversation: current.ID, Workspace: current.WorkspaceID, User: c.owner.id}
	reads := make([]ConversationFileRead, 0, maxFileReads+5)
	for i := range maxFileReads + 5 {
		reads = append(reads, cloudRead(fmt.Sprintf("drive:7:f%04d", i), fmt.Sprintf("2026-03-05T00:%02d:%02d.000Z", i/60%60, i%60), nil))
	}
	if _, err := MarkOwnerOnly(t.Context(), c.db, p, reads...); err != nil {
		t.Fatal(err)
	}
	if n := c.storedReads(current); n != maxFileReads {
		t.Fatalf("%d reads kept, want %d", n, maxFileReads)
	}
	var oldest int
	if err := c.db.QueryRow(`SELECT count(*) FROM conversation_file_reads WHERE conversation_id = ? AND ref = 'drive:7:f0000'`, current.ID).Scan(&oldest); err != nil || oldest != 0 {
		t.Fatalf("the oldest read was kept: %d, %v", oldest, err)
	}
}

func TestReadsGoWithTheirConversationAndItsOwner(t *testing.T) {
	c := newCitationEnv(t)
	current := c.owner.create(c.ws, nil)
	if _, err := MarkOwnerOnly(t.Context(), c.db, Principal{Conversation: current.ID, Workspace: current.WorkspaceID, User: c.owner.id}, cloudRead("drive:7:a", "2026-03-05T00:00:00.000Z", nil)); err != nil {
		t.Fatal(err)
	}
	if n := c.storedReads(current); n != 1 {
		t.Fatalf("%d reads stored", n)
	}
	if _, err := DeleteOwned(t.Context(), c.db, c.owner.id); err != nil {
		t.Fatal(err)
	}
	if n := c.storedReads(current); n != 0 {
		t.Fatalf("%d reads left after the owner's conversations were deleted", n)
	}
}
