package conversations

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/auth"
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

func (c citationEnv) principal(conv Conversation) Principal {
	return Principal{Conversation: conv.ID, Workspace: conv.WorkspaceID, User: c.owner.id}
}

func (c citationEnv) recordReads(conv Conversation, reads ...ConversationFileRead) {
	c.t.Helper()
	if recorded, err := RecordFileReads(c.t.Context(), c.db, c.principal(conv), reads...); err != nil || !recorded {
		c.t.Fatalf("recording %+v = %v, %v", reads, recorded, err)
	}
}

func TestTheOwnerSeesTheCloudFilesTheConversationRead(t *testing.T) {
	c := newCitationEnv(t)
	current := c.owner.create(c.ws, nil)
	c.mark(current)
	modified := "2026-03-04T05:06:07.000Z"
	c.recordReads(current, cloudRead("drive:7:a", "2026-03-05T00:00:00.000Z", &modified))
	c.recordReads(current, cloudRead("drive:7:b", "2026-03-06T00:00:00.000Z", nil), cloudRead("drive:7:a", "2026-03-07T00:00:00.000Z", &modified))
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

func TestAnOlderReadThatCommitsLaterKeepsTheNewerReadsMetadata(t *testing.T) {
	c := newCitationEnv(t)
	current := c.owner.create(c.ws, nil)
	c.mark(current)
	newer, older := "2026-03-06T00:00:00.000Z", "2026-03-01T00:00:00.000Z"
	c.recordReads(current, ConversationFileRead{Ref: "drive:7:a", Source: "Renamed Drive", ModifiedAt: &newer, RetrievedAt: "2026-03-07T00:00:00.000Z"})
	c.recordReads(current, ConversationFileRead{Ref: "drive:7:a", Source: "Team Drive", ModifiedAt: &older, RetrievedAt: "2026-03-02T00:00:00.000Z"})
	got := c.fileReads(current)
	if len(got) != 1 || got[0].Source != "Renamed Drive" || got[0].ModifiedAt == nil || *got[0].ModifiedAt != newer || got[0].RetrievedAt != "2026-03-07T00:00:00.000Z" {
		t.Fatalf("reads = %+v: the older read overwrote the newer one", got)
	}
}

func TestNoOneButTheOwnerSeesTheCloudFilesAConversationRead(t *testing.T) {
	c := newCitationEnv(t)
	viewer := c.invite(c.owner, c.ws, "viewer@example.com")
	participant := c.invite(c.owner, c.ws, "participant@example.com")
	outsider := c.invite(c.owner, c.ws, "outsider@example.com")
	current := c.owner.create(c.ws, nil)
	c.mark(current)
	c.recordReads(current, cloudRead("drive:7:secret", "2026-03-05T00:00:00.000Z", nil))
	if _, err := c.db.Exec(`UPDATE conversations SET owner_only_content = 0 WHERE id = ?`, current.ID); err != nil {
		t.Fatal(err)
	}
	c.addViewer(current, viewer)
	if _, err := c.db.Exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'participant', ?)`, current.ID, participant.id, c.owner.id); err != nil {
		t.Fatal(err)
	}
	reads := path(c.ws, fmt.Sprintf("/%d/file-reads", current.ID))
	for who, tc := range map[string]struct {
		as     *client
		status int
		code   string
	}{
		"the viewer":      {viewer, http.StatusForbidden, "conversation_read_only"},
		"the participant": {participant, http.StatusForbidden, "conversation_read_only"},
		"another member":  {outsider, http.StatusNotFound, "conversation_not_found"},
	} {
		rec := tc.as.expect(tc.status, http.MethodGet, reads, nil)
		if got := decode[apiError](t, rec).Code; got != tc.code || strings.Contains(rec.Body.String(), "drive:7") {
			t.Fatalf("%s: %s", who, rec.Body.String())
		}
	}
	req := httptest.NewRequest(http.MethodGet, reads, nil)
	req.Header.Set("Authorization", "Bearer "+auth.AccessTokenPrefix+"unused")
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || decode[apiError](t, rec).Code != "token_refused" || strings.Contains(rec.Body.String(), "drive:7") {
		t.Fatalf("an access token: %d %s", rec.Code, rec.Body.String())
	}
	other := c.owner.create(c.ws, nil)
	if got := c.fileReads(other); len(got) != 0 {
		t.Fatalf("another conversation shows the reads: %+v", got)
	}
}

func TestNoReadIsRecordedForAConversationThatIsNotTheOwnersAlone(t *testing.T) {
	read := cloudRead("drive:7:a", "2026-03-05T00:00:00.000Z", nil)
	for name, prepare := range map[string]func(c citationEnv, conv Conversation){
		"unmarked": func(citationEnv, Conversation) {},
		"shared": func(c citationEnv, conv Conversation) {
			c.mark(conv)
			if _, err := c.db.Exec(`UPDATE conversations SET owner_only_content = 0 WHERE id = ?`, conv.ID); err != nil {
				c.t.Fatal(err)
			}
			c.addViewer(conv, c.invite(c.owner, c.ws, "reader@example.com"))
			if _, err := c.db.Exec(`UPDATE conversations SET owner_only_content = 1 WHERE id = ?`, conv.ID); err != nil {
				c.t.Fatal(err)
			}
		},
		"archived": func(c citationEnv, conv Conversation) {
			c.mark(conv)
			if _, err := c.db.Exec(`UPDATE conversations SET archived_at = '2026-03-05T00:00:00.000Z' WHERE id = ?`, conv.ID); err != nil {
				c.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCitationEnv(t)
			current := c.owner.create(c.ws, nil)
			prepare(c, current)
			if recorded, err := RecordFileReads(t.Context(), c.db, c.principal(current), read); err != nil || recorded {
				t.Fatalf("record = %v, %v", recorded, err)
			}
			if n := c.storedReads(current); n != 0 {
				t.Fatalf("%d reads recorded", n)
			}
		})
	}
}

func TestAReadTheTableRefusesIsAnErrorAndRecordsNothing(t *testing.T) {
	c := newCitationEnv(t)
	current := c.owner.create(c.ws, nil)
	c.mark(current)
	good := cloudRead("drive:7:a", "2026-03-05T00:00:00.000Z", nil)
	bad := ConversationFileRead{Ref: "drive:7:b", Source: "", RetrievedAt: "2026-03-05T00:00:00.000Z"}
	if _, err := RecordFileReads(t.Context(), c.db, c.principal(current), good, bad); err == nil {
		t.Fatal("a read the table refuses was accepted")
	}
	if n := c.storedReads(current); n != 0 {
		t.Fatalf("%d reads recorded from a refused batch", n)
	}
}

func TestAConversationKeepsAtMostItsNewestReads(t *testing.T) {
	c := newCitationEnv(t)
	current := c.owner.create(c.ws, nil)
	c.mark(current)
	reads := make([]ConversationFileRead, 0, maxFileReads+5)
	for i := range maxFileReads + 5 {
		reads = append(reads, cloudRead(fmt.Sprintf("drive:7:f%04d", i), fmt.Sprintf("2026-03-05T00:%02d:%02d.000Z", i/60%60, i%60), nil))
	}
	c.recordReads(current, reads...)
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
	c.mark(current)
	c.recordReads(current, cloudRead("drive:7:a", "2026-03-05T00:00:00.000Z", nil))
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
