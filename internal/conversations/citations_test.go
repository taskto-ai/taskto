package conversations

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"
)

const privateSpace = 41

type citationEnv struct {
	*filesEnv
	owner *client
}

func newCitationEnv(t *testing.T) citationEnv {
	f, owner := newFilesEnv(t)
	f.svc.SetPublicURL("https://taskto.example")
	f.svc.SetPrivateSpaceCheck(func(_ context.Context, workspace, user, space int64) bool {
		return workspace == f.ws && user == owner.id && space == privateSpace
	})
	return citationEnv{f, owner}
}

func (c citationEnv) doc(space int64, name string) string {
	item := url.PathEscape(fmt.Sprintf("%d:%s", space, name))
	return fmt.Sprintf("[%s](/w/%d/knowledge/%s)", name, c.ws, item)
}

func (c citationEnv) record(conv Conversation) {
	c.t.Helper()
	in := c.lastInput(conv)
	raw := fmt.Sprintf(`{"id":1,"kind":"taskto.input","data":%s}`, in.Entry.Data)
	c.rt.mu.Lock()
	defer c.rt.mu.Unlock()
	c.rt.rawEntries = map[int64][]json.RawMessage{conv.agentIDForTest(c.t, c.env): {json.RawMessage(raw)}}
}

func (c citationEnv) refuseShare(conv Conversation, reader *client) {
	c.t.Helper()
	member := path(c.ws, fmt.Sprintf("/%d/members/%d", conv.ID, reader.id))
	for _, role := range []string{"viewer", "participant"} {
		c.owner.expectCode(http.StatusConflict, "conversation_private_attachments", http.MethodPut, member, map[string]any{"role": role})
	}
}

func TestACitedPrivateDocumentStopsTheConversationFromBeingSharedLater(t *testing.T) {
	c := newCitationEnv(t)
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	current := c.owner.create(c.ws, nil)

	if res := c.post(c.owner, current, "see "+c.doc(privateSpace, "notes/plan.md")); res.code != http.StatusAccepted {
		t.Fatalf("the send = %d %s", res.code, res.body)
	}
	if !entryOf(t, c.lastInput(current)).Cited {
		t.Fatal("the entry doesn't record the citation of a private document")
	}
	c.record(current)

	c.refuseShare(current, reader)
	available := decode[ShareAvailability](t, c.owner.expect(http.StatusOK, http.MethodGet, path(c.ws, fmt.Sprintf("/%d/share-availability", current.ID)), nil))
	if !available.PrivateAttachments {
		t.Fatal("the share dialog isn't told the conversation holds a private citation")
	}
}

func TestAPrivateDocumentCannotBeCitedInAConversationOthersRead(t *testing.T) {
	c := newCitationEnv(t)
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	current := c.owner.create(c.ws, nil)
	if _, err := c.db.Exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'viewer', ?)`,
		current.ID, reader.id, c.owner.id); err != nil {
		t.Fatal(err)
	}

	c.expectCode(c.post(c.owner, current, "see "+c.doc(privateSpace, "plan.md")), http.StatusConflict, "conversation_files_shared")
	if n := c.inputsTo(current); n != 0 {
		t.Fatalf("the agent got %d messages for a refused citation", n)
	}
	if res := c.post(c.owner, current, "see "+c.doc(52, "plan.md")); res.code != http.StatusAccepted {
		t.Fatalf("a document of a shared space = %d %s", res.code, res.body)
	}
}

func TestOnlyLinksToThePrivateSpaceOrMyFilesAreCitations(t *testing.T) {
	c := newCitationEnv(t)
	current := c.owner.create(c.ws, nil)
	others := []string{
		"see " + c.doc(52, "plan.md"),
		"see /w/999/knowledge/" + url.PathEscape("41:plan.md"),
		fmt.Sprintf("see https://other.example/w/%d/files/folder", c.ws),
		fmt.Sprintf("see /w/%d/knowledge", c.ws),
		"plain text about 41:plan.md",
	}
	for _, text := range others {
		if res := c.post(c.owner, current, text); res.code != http.StatusAccepted {
			t.Fatalf("%q = %d %s", text, res.code, res.body)
		}
		if entryOf(t, c.lastInput(current)).Cited {
			t.Fatalf("%q was recorded as a private citation", text)
		}
	}
	cited := []string{
		fmt.Sprintf("see /w/%d/files/%s", c.ws, url.PathEscape("folder:attachments/.personal/x")),
		fmt.Sprintf("see https://taskto.example/w/%d/knowledge/%s?v=abc", c.ws, url.PathEscape("41:plan.md")),
		fmt.Sprintf("see [x](/w/%d/knowledge/41)", c.ws),
		fmt.Sprintf("see /w/%d/knowledge/41%%3Aplan.md", c.ws),
	}
	for _, text := range cited {
		if res := c.post(c.owner, current, text); res.code != http.StatusAccepted {
			t.Fatalf("%q = %d %s", text, res.code, res.body)
		}
		if !entryOf(t, c.lastInput(current)).Cited {
			t.Fatalf("%q was not recorded as a private citation", text)
		}
	}
}

func TestAParticipantsOwnLinksAreNotPrivateCitations(t *testing.T) {
	c := newCitationEnv(t)
	member := c.invite(c.owner, c.ws, "member@example.com")
	current := c.owner.create(c.ws, nil)
	if _, err := c.db.Exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'participant', ?)`,
		current.ID, member.id, c.owner.id); err != nil {
		t.Fatal(err)
	}
	c.svc.SetPrivateSpaceCheck(func(context.Context, int64, int64, int64) bool { return true })

	if res := c.post(member, current, "see "+c.doc(privateSpace, "plan.md")); res.code != http.StatusAccepted {
		t.Fatalf("the send = %d %s", res.code, res.body)
	}
	if entryOf(t, c.lastInput(current)).Cited {
		t.Fatal("a participant's message was recorded as the owner's private citation")
	}
}
