package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

const privateSpace = 41

type citationEnv struct {
	*filesEnv
	owner   *client
	lookups *atomic.Int64
	failing *atomic.Bool
}

var errLookup = errors.New("the space lookup failed")

func newCitationEnv(t *testing.T) citationEnv {
	f, owner := newFilesEnv(t)
	f.svc.SetPublicURL("https://taskto.example")
	c := citationEnv{f, owner, &atomic.Int64{}, &atomic.Bool{}}
	f.svc.SetPrivateSpaceCheck(func(_ context.Context, workspace, user, space int64) (bool, error) {
		c.lookups.Add(1)
		if c.failing.Load() {
			return false, errLookup
		}
		return workspace == f.ws && user == owner.id && space == privateSpace, nil
	})
	return c
}

func (c citationEnv) cites(text string) bool {
	c.t.Helper()
	cited, err := c.svc.citesPrivateFiles(context.Background(), c.ws, c.owner.id, text)
	if err != nil {
		c.t.Fatal(err)
	}
	return cited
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
		fmt.Sprintf("see /w/%d/filesystem and show/%d/files", c.ws, c.ws),
		"see w/999/files/folder",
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
	cited = append(cited, c.privateForms()...)
	for _, text := range cited {
		if res := c.post(c.owner, current, text); res.code != http.StatusAccepted {
			t.Fatalf("%q = %d %s", text, res.code, res.body)
		}
		if !entryOf(t, c.lastInput(current)).Cited {
			t.Fatalf("%q was not recorded as a private citation", text)
		}
	}
}

func (c citationEnv) privateForms() []string {
	item := url.PathEscape("41:plan.md")
	ws := c.ws
	return []string{
		fmt.Sprintf("see https://other.example/w/%d/files/folder", ws),
		fmt.Sprintf("see http://localhost:8080/w/%d/knowledge/%s", ws, item),
		fmt.Sprintf("see [x](https://192.168.1.5:3000/w/%d/knowledge/%s?v=abc#top)", ws, item),
		fmt.Sprintf("see <https://app.example/w/%d/knowledge/%s>", ws, item),
		fmt.Sprintf("see [x](w/%d/knowledge/%s)", ws, item),
		fmt.Sprintf("see [x](./w/%d/knowledge/%s)", ws, item),
		fmt.Sprintf("see [x](../../w/%d/knowledge/%s)", ws, item),
		fmt.Sprintf("see [x](//app.example/w/%d/knowledge/%s)", ws, item),
		fmt.Sprintf("see [x](/w/%d/conversations/../knowledge/%s)", ws, item),
		fmt.Sprintf("see [x](/w/%d/conversations/%%2e%%2e/knowledge/%s)", ws, item),
		fmt.Sprintf("see [x](/w/%d/./knowledge/%s)", ws, item),
		fmt.Sprintf("see [x](\\w\\%d\\knowledge\\%s)", ws, item),
		fmt.Sprintf("see [x](/w/%d/knowledge/%s\n)", ws, item),
		fmt.Sprintf("see [x](w/%d/knowle\ndge/%s)", ws, item),
		fmt.Sprintf("[x]: /w/%d/knowledge/41%%3Aa\n\nsee [x]", ws),
		fmt.Sprintf("see [x](/w/%d/knowledge/%%34%%31%%3Aplan.md)", ws),
		fmt.Sprintf("see [x](/w/%d/files)", ws),
		fmt.Sprintf("see [x](w/%d/files/)", ws),
	}
}

func TestEveryRouteFormTheWebRouterAcceptsIsRecognised(t *testing.T) {
	c := newCitationEnv(t)
	for _, text := range c.privateForms() {
		if !c.cites(text) {
			t.Errorf("%q is not recognised as a private citation", text)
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
	c.svc.SetPrivateSpaceCheck(func(context.Context, int64, int64, int64) (bool, error) { return true, nil })

	if res := c.post(member, current, "see "+c.doc(privateSpace, "plan.md")); res.code != http.StatusAccepted {
		t.Fatalf("the send = %d %s", res.code, res.body)
	}
	if entryOf(t, c.lastInput(current)).Cited {
		t.Fatal("a participant's message was recorded as the owner's private citation")
	}
}

func (c citationEnv) startRoutine(key, prompt string) (Started, error) {
	return c.svc.Start(context.Background(), Start{
		Workspace: c.ws, User: c.owner.id, Prompt: prompt,
		Origin: Origin{Kind: "routine", Key: key, RoutineID: 2},
	})
}

func (c citationEnv) transcript(conv Conversation, entries ...string) {
	raw := make([]json.RawMessage, len(entries))
	for i, entry := range entries {
		raw[i] = json.RawMessage(entry)
	}
	c.rt.mu.Lock()
	defer c.rt.mu.Unlock()
	if c.rt.rawEntries == nil {
		c.rt.rawEntries = map[int64][]json.RawMessage{}
	}
	c.rt.rawEntries[conv.agentIDForTest(c.t, c.env)] = raw
}

func TestAStartedPromptThatCitesAPrivateDocumentStopsTheConversationFromBeingShared(t *testing.T) {
	c := newCitationEnv(t)
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	prompt := "summarize " + c.doc(privateSpace, "notes/plan.md")

	started, err := c.startRoutine("routine-run:1", prompt)
	if err != nil {
		t.Fatal(err)
	}
	line, err := json.Marshal(prompt)
	if err != nil {
		t.Fatal(err)
	}
	c.transcript(started.Conversation, fmt.Sprintf(`{"id":1,"kind":"pi.user","model":[{"role":"user","content":%s}]}`, line))
	c.refuseShare(started.Conversation, reader)

	plain, err := c.startRoutine("routine-run:2", "summarize "+c.doc(52, "plan.md"))
	if err != nil {
		t.Fatal(err)
	}
	c.transcript(plain.Conversation, `{"id":1,"kind":"pi.user","model":[{"role":"user","content":[{"type":"text","text":"see [x](/w/1/knowledge/52%3Aplan.md)"}]}]}`)
	c.owner.expect(http.StatusOK, http.MethodPut, path(c.ws, fmt.Sprintf("/%d/members/%d", plain.Conversation.ID, reader.id)), map[string]any{"role": "viewer"})
}

func TestAStartedPromptIsRefusedInAConversationOthersAlreadyRead(t *testing.T) {
	c := newCitationEnv(t)
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	started, err := c.startRoutine("routine-run:1", "hello")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.Exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'viewer', ?)`,
		started.Conversation.ID, reader.id, c.owner.id); err != nil {
		t.Fatal(err)
	}
	if _, err := c.startRoutine("routine-run:1", "again "+c.doc(privateSpace, "plan.md")); !errors.Is(err, ErrCitesPrivateFile) {
		t.Fatalf("the start = %v, want ErrCitesPrivateFile", err)
	}
	if n := c.inputsTo(started.Conversation); n != 1 {
		t.Fatalf("the agent got %d prompts, want only the first", n)
	}
}

func TestANoteThatCitesAPrivateDocumentIsRefusedWhereOthersReadAndBlocksSharingLater(t *testing.T) {
	c := newCitationEnv(t)
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	member := c.invite(c.owner, c.ws, "member@example.com")
	alone := c.owner.create(c.ws, nil)
	note := "context: " + c.doc(privateSpace, "plan.md")

	c.owner.expect(http.StatusAccepted, http.MethodPost, notesPath(c.ws, alone.ID), map[string]any{"content": note})
	line, err := json.Marshal(note)
	if err != nil {
		t.Fatal(err)
	}
	c.transcript(alone, fmt.Sprintf(`{"id":1,"kind":"taskto.note","data":{"v":1,"author":%d,"text":%s}}`, c.owner.id, line))
	c.refuseShare(alone, reader)

	shared := c.owner.create(c.ws, nil)
	if _, err := c.db.Exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'participant', ?)`,
		shared.ID, member.id, c.owner.id); err != nil {
		t.Fatal(err)
	}
	c.owner.expectCode(http.StatusConflict, "conversation_files_shared", http.MethodPost, notesPath(c.ws, shared.ID), map[string]any{"content": note})
	c.owner.expect(http.StatusAccepted, http.MethodPost, notesPath(c.ws, shared.ID), map[string]any{"content": "context: " + c.doc(52, "plan.md")})
	c.rt.mu.Lock()
	got := len(c.rt.notes[shared.agentIDForTest(t, c.env)])
	c.rt.mu.Unlock()
	if got != 1 {
		t.Fatalf("the shared conversation got %d notes, want only the plain one", got)
	}
}

func TestEverySpaceACitationNamesIsChecked(t *testing.T) {
	c := newCitationEnv(t)
	var text strings.Builder
	for space := int64(1); space <= 12; space++ {
		if space != privateSpace {
			text.WriteString(c.doc(space, "a.md") + " " + c.doc(space, "b.md") + " ")
		}
	}
	if c.cites(text.String()) {
		t.Fatal("twelve shared spaces were taken for a private citation")
	}
	text.WriteString(c.doc(privateSpace, "c.md"))
	if !c.cites(text.String()) {
		t.Fatal("a private space named after twelve shared ones was missed")
	}
}
