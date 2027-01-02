package conversations

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apitypes/nonnull"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/memory"
	"taskto.ai/taskto/internal/waiting"
)

type memoryEnv struct {
	*env
	owner *client
	ws    int64
	mem   *memory.Service
}

func memoryPath(ws int64, rest string) string {
	return fmt.Sprintf("/api/workspaces/%d/memory%s", ws, rest)
}

func newMemoryEnv(t *testing.T) *memoryEnv {
	t.Helper()
	e := newEnv(t, false)
	owner, ws := e.setup()
	e.svc.SetCapabilities(func(id, agentID int64) string { return fmt.Sprintf("cap-%d-%d", id, agentID) })
	m := &memoryEnv{env: e, owner: owner, ws: ws, mem: memory.New(e.db)}
	m.turn(owner, true)
	return m
}

func (m *memoryEnv) turn(c *client, on bool) {
	m.t.Helper()
	c.expect(http.StatusOK, http.MethodPut, memoryPath(m.ws, ""), map[string]any{"enabled": on})
}

func (m *memoryEnv) of(c *client) memory.Memory {
	m.t.Helper()
	return decode[memory.Memory](m.t, c.expect(http.StatusOK, http.MethodGet, memoryPath(m.ws, ""), nil))
}

func (m *memoryEnv) chatOf(c *client, conv Conversation) memory.Chat {
	return memory.Chat{Person: memory.Person{Workspace: m.ws, User: c.id}, Conversation: conv.ID}
}

func (m *memoryEnv) propose(c *client, conv Conversation, text string) int64 {
	m.t.Helper()
	id, err := m.mem.Propose(m.t.Context(), m.chatOf(c, conv), text)
	if err != nil {
		m.t.Fatal(err)
	}
	return id
}

func proposalPath(ws, id int64, rest string) string {
	return memoryPath(ws, fmt.Sprintf("/proposals/%d%s", id, rest))
}

func (m *memoryEnv) approve(c *client, id int64, proposed, text string, agentOnly bool) memory.Note {
	m.t.Helper()
	p := decode[memory.Proposal](m.t, c.expect(http.StatusOK, http.MethodPost, proposalPath(m.ws, id, "/approve"),
		map[string]any{"proposed": proposed, "text": text, "agent_only": agentOnly}))
	if p.State != memory.Approved || p.Text != nil || p.Note == nil || p.Note.Text != text {
		m.t.Fatalf("approved %+v", p)
	}
	return *p.Note
}

func (m *memoryEnv) remember(c *client, text string) memory.Note {
	m.t.Helper()
	return m.approve(c, m.propose(c, c.createBare(m.ws, allDefaults), text), text, text, false)
}

func (m *memoryEnv) send(c *client, conv Conversation) {
	m.t.Helper()
	c.expect(http.StatusAccepted, http.MethodPost, path(m.ws, fmt.Sprintf("/%d/messages", conv.ID)), map[string]any{"content": "hello"})
}

func (m *memoryEnv) started(c *client, body map[string]any) Conversation {
	m.t.Helper()
	conv := c.createBare(m.ws, body)
	m.send(c, conv)
	return conv
}

func (m *memoryEnv) given(c *client, conv Conversation) string {
	m.t.Helper()
	text, err := m.mem.ForTurn(m.t.Context(), m.chatOf(c, conv))
	if err != nil {
		m.t.Fatal(err)
	}
	return text
}

func (m *memoryEnv) startedWith(c *client, conv Conversation) []memory.ChatNote {
	m.t.Helper()
	return decode[memory.ChatNotes](m.t, c.expect(http.StatusOK, http.MethodGet, path(m.ws, fmt.Sprintf("/%d/memory", conv.ID)), nil)).Notes
}

func (m *memoryEnv) ownerOnly(conv Conversation) bool {
	return m.count(`SELECT owner_only_content FROM conversations WHERE id = ?`, conv.ID) == 1
}

const shortAnswers = "Prefers short answers"

func TestMemoryIsOffUntilThePersonTurnsItOn(t *testing.T) {
	m := newMemoryEnv(t)
	member := m.invite(m.owner, m.ws, "member@example.com")
	if got := m.of(member); got.Enabled || len(got.Notes) != 0 {
		t.Fatalf("a member who chose nothing: %+v", got)
	}
	conv := member.createBare(m.ws, allDefaults)
	if _, err := m.mem.Propose(t.Context(), m.chatOf(member, conv), shortAnswers); !errors.Is(err, memory.ErrOff) {
		t.Fatalf("proposing with memory off: %v", err)
	}
	m.owner.expect(http.StatusBadRequest, http.MethodPut, memoryPath(m.ws, ""), map[string]any{})
}

func TestAnUnapprovedNoteNeverReachesAChat(t *testing.T) {
	m := newMemoryEnv(t)
	source := m.owner.createBare(m.ws, allDefaults)
	waiting := m.propose(m.owner, source, shortAnswers)
	refused := m.propose(m.owner, source, "Likes the colour green")
	m.owner.expect(http.StatusOK, http.MethodPost, proposalPath(m.ws, refused, "/refuse"), nil)
	next := m.started(m.owner, allDefaults)
	if got := m.given(m.owner, next); got != "" || m.ownerOnly(next) || len(m.startedWith(m.owner, next)) != 0 || len(m.of(m.owner).Notes) != 0 {
		t.Fatalf("a chat got %q", got)
	}
	if m.count(`SELECT count(*) FROM memory_proposals WHERE id = ? AND text IS NULL`, refused) != 1 {
		t.Fatal("a refused note kept its text")
	}
	m.owner.expectCode(http.StatusConflict, "memory_answered", http.MethodPost, proposalPath(m.ws, refused, "/approve"),
		map[string]any{"proposed": "Likes the colour green", "text": "Likes the colour green"})

	m.approve(m.owner, waiting, shortAnswers, shortAnswers, false)
	if got := m.given(m.owner, next); got != "" {
		t.Fatalf("a chat that had begun got %q", got)
	}
	after := m.started(m.owner, allDefaults)
	if got := m.given(m.owner, after); !strings.Contains(got, shortAnswers) || strings.Contains(got, "green") {
		t.Fatalf("the next chat got %q", got)
	}
}

func TestAnApprovalCoversOnlyTheTextThatWasShown(t *testing.T) {
	m := newMemoryEnv(t)
	id := m.propose(m.owner, m.owner.createBare(m.ws, allDefaults), shortAnswers)
	approve := proposalPath(m.ws, id, "/approve")
	m.owner.expectCode(http.StatusConflict, "memory_changed", http.MethodPost, approve, map[string]any{"proposed": "Prefers long answers", "text": "Prefers long answers"})
	m.owner.expectCode(http.StatusConflict, "memory_changed", http.MethodPost, approve, map[string]any{"text": shortAnswers})
	if _, err := m.db.Exec(`UPDATE memory_proposals SET text = 'Something else' WHERE id = ?`, id); err == nil {
		t.Fatal("a proposal's text changed after it was made")
	}
	if len(m.of(m.owner).Notes) != 0 {
		t.Fatal("a refused approval saved a note")
	}
	note := m.approve(m.owner, id, shortAnswers, "Prefers very short answers", false)
	edit := memoryPath(m.ws, fmt.Sprintf("/notes/%d", note.ID))
	chat := m.started(m.owner, allDefaults)
	m.owner.expect(http.StatusOK, http.MethodPut, edit, map[string]any{"text": "Prefers tables", "version": note.Version})
	m.owner.expectCode(http.StatusConflict, "memory_changed", http.MethodPut, edit, map[string]any{"text": "Prefers lists", "version": note.Version})
	if got := m.of(m.owner).Notes; len(got) != 1 || got[0].Text != "Prefers tables" || got[0].Version != 2 {
		t.Fatalf("notes %+v", got)
	}
	if got := m.given(m.owner, chat); got != "" {
		t.Fatalf("a chat that started before the edit still gets %q", got)
	}
	if got := m.startedWith(m.owner, chat); len(got) != 1 || got[0].State != "changed" {
		t.Fatalf("started with %+v", got)
	}
}

func TestEachChangeOfTheNotesIsAuditedInItsTransactionWithoutTheirText(t *testing.T) {
	m := newMemoryEnv(t)
	row := func(details string) string {
		return fmt.Sprintf("actor=%d workspace=%d user=%d %s", m.owner.id, m.ws, m.owner.id, details)
	}
	first := m.remember(m.owner, shortAnswers)
	m.remember(m.owner, "Works in the mornings")
	m.remember(m.owner, "Likes tables")
	one := memoryPath(m.ws, fmt.Sprintf("/notes/%d", first.ID))
	edit := func(status int, version int64, text string) {
		t.Helper()
		m.owner.expect(status, http.MethodPut, one, map[string]any{"text": text, "version": version})
	}
	waiting := m.propose(m.owner, m.owner.createBare(m.ws, allDefaults), "Waits")
	m.exec(`CREATE TRIGGER fail_event BEFORE INSERT ON audit_events WHEN NEW.action LIKE 'memory_note%' BEGIN SELECT RAISE(ABORT, 'no event'); END`)
	edit(http.StatusInternalServerError, 1, "Changed")
	m.owner.expect(http.StatusInternalServerError, http.MethodDelete, one+"?version=1", nil)
	m.owner.expect(http.StatusInternalServerError, http.MethodDelete, memoryPath(m.ws, "/notes"), nil)
	m.owner.expect(http.StatusInternalServerError, http.MethodPost, proposalPath(m.ws, waiting, "/approve"), map[string]any{"proposed": "Waits", "text": "Waits"})
	if notes := m.of(m.owner).Notes; len(notes) != 3 || notes[2].Text != shortAnswers {
		t.Fatalf("a failing event left %+v", notes)
	}
	m.exec(`DROP TRIGGER fail_event`)
	edit(http.StatusOK, 1, "Changed")
	edit(http.StatusOK, 2, "Changed")
	m.owner.expect(http.StatusOK, http.MethodDelete, one+"?version=2", nil)
	m.owner.expect(http.StatusOK, http.MethodDelete, memoryPath(m.ws, "/notes"), nil)
	m.owner.expect(http.StatusOK, http.MethodDelete, memoryPath(m.ws, "/notes"), nil)
	for action, want := range map[string][]string{
		audit.MemoryNoteSaved:    {row("{}"), row("{}"), row("{}")},
		audit.MemoryNoteChanged:  {row("{}")},
		audit.MemoryNotesRemoved: {row(`{"notes":1}`), row(`{"notes":2}`)},
	} {
		if got := m.auditRows(action); !slices.Equal(got, want) {
			t.Errorf("%s = %v, want %v", action, got, want)
		}
	}
}

func TestADeletedNoteLeavesEveryChat(t *testing.T) {
	m := newMemoryEnv(t)
	first, second := m.remember(m.owner, shortAnswers), m.remember(m.owner, "Works in Lisbon")
	chat := m.started(m.owner, allDefaults)
	if got := m.startedWith(m.owner, chat); len(got) != 2 || got[0].State != "sent" || *got[0].Text != shortAnswers {
		t.Fatalf("started with %+v", got)
	}
	m.owner.expect(http.StatusOK, http.MethodDelete, memoryPath(m.ws, fmt.Sprintf("/notes/%d?version=1", first.ID)), nil)
	if got := m.given(m.owner, chat); strings.Contains(got, shortAnswers) || !strings.Contains(got, second.Text) {
		t.Fatalf("after deleting one: %q", got)
	}
	if m.count(`SELECT count(*) FROM conversation_memory_notes WHERE text = ?`, shortAnswers) != 0 {
		t.Fatal("a deleted note's text was kept")
	}
	m.turn(m.owner, false)
	if got := m.given(m.owner, chat); got != "" || m.startedWith(m.owner, chat)[1].State != "off" {
		t.Fatalf("with memory off: %q", got)
	}
	m.turn(m.owner, true)
	m.owner.expect(http.StatusOK, http.MethodDelete, memoryPath(m.ws, "/notes"), nil)
	if got := m.given(m.owner, chat); got != "" || len(m.of(m.owner).Notes) != 0 {
		t.Fatalf("after deleting all: %q", got)
	}
	for _, n := range m.startedWith(m.owner, chat) {
		if n.State != "deleted" || n.Text != nil {
			t.Fatalf("started with %+v", n)
		}
	}
}

func TestOnlyAPrivateChatThePersonStartedHasMemory(t *testing.T) {
	m := newMemoryEnv(t)
	m.remember(m.owner, shortAnswers)
	reader := m.invite(m.owner, m.ws, "reader@example.com")
	poster := m.invite(m.owner, m.ws, "poster@example.com")

	had := m.owner.createBare(m.ws, allDefaults)
	pending := m.propose(m.owner, had, "Works in Lisbon")
	m.owner.expect(http.StatusOK, http.MethodPut, path(m.ws, fmt.Sprintf("/%d/members/%d", had.ID, poster.id)), map[string]any{"role": "participant"})
	m.owner.expect(http.StatusNoContent, http.MethodDelete, path(m.ws, fmt.Sprintf("/%d/members/%d", had.ID, poster.id)), nil)
	m.owner.expect(http.StatusNotFound, http.MethodGet, proposalPath(m.ws, pending, ""), nil)
	viewed := m.owner.createBare(m.ws, allDefaults)
	m.shareWith(m.owner, m.ws, viewed.ID, reader)
	routine, err := m.svc.Start(t.Context(), Start{Workspace: m.ws, User: m.owner.id, Prompt: "go", Tools: true, Origin: Origin{Kind: "routine", Key: "routine:1"}})
	if err != nil {
		t.Fatal(err)
	}
	app, err := m.svc.Start(t.Context(), Start{Workspace: m.ws, User: m.owner.id, Prompt: "go", Origin: Origin{Kind: "app", Key: "app:1"}})
	if err != nil {
		t.Fatal(err)
	}
	for name, conv := range map[string]Conversation{
		"a chat that had a participant": had, "a chat with a reader": viewed, "a chat without the person's defaults": m.owner.createBare(m.ws, nil),
	} {
		m.send(m.owner, conv)
		if !slices.Contains(m.lastSent(conv.agentIDForTest(t, m.env)).HiddenTools, memoryTool) {
			t.Errorf("%s: the tool is offered", name)
		}
		m.wantNoMemory(name, conv)
	}
	m.wantNoMemory("a routine", routine.Conversation)
	m.wantNoMemory("an app", app.Conversation)
	for name, conv := range map[string]Conversation{"a routine": routine.Conversation, "an app": app.Conversation} {
		if !slices.Contains(m.lastSent(conv.agentIDForTest(t, m.env)).HiddenTools, memoryTool) {
			t.Errorf("%s: the tool is offered", name)
		}
	}
	mine := m.started(m.owner, allDefaults)
	if slices.Contains(m.lastSent(mine.agentIDForTest(t, m.env)).HiddenTools, memoryTool) || m.given(m.owner, mine) == "" {
		t.Fatal("the person's own chat has no memory: the test proves nothing")
	}
}

func (m *memoryEnv) wantNoMemory(name string, conv Conversation) {
	m.t.Helper()
	if got := m.given(m.owner, conv); got != "" || m.count(`SELECT count(*) FROM conversation_memory_notes WHERE conversation_id = ?`, conv.ID) != 0 {
		m.t.Errorf("%s got %q", name, got)
	}
	if _, err := m.mem.Propose(m.t.Context(), m.chatOf(m.owner, conv), "Works in Porto"); !errors.Is(err, memory.ErrNotHere) {
		m.t.Errorf("%s: proposing = %v", name, err)
	}
}

func TestAChatThatEverHadCompanyNeverGetsNotesAgain(t *testing.T) {
	m := newMemoryEnv(t)
	reader := m.invite(m.owner, m.ws, "reader@example.com")
	conv := m.owner.createBare(m.ws, allDefaults)
	m.shareWith(m.owner, m.ws, conv.ID, reader)
	m.owner.expect(http.StatusNoContent, http.MethodDelete, path(m.ws, fmt.Sprintf("/%d/members/%d", conv.ID, reader.id)), nil)
	m.exec(`UPDATE conversations SET owner_only_content = 1 WHERE id = ?`, conv.ID)
	note := m.remember(m.owner, shortAnswers)
	if _, err := m.db.Exec(`INSERT INTO conversation_memory_notes (conversation_id, position, note_id, note_version, text) VALUES (?, 0, ?, 1, 'x')`, conv.ID, note.ID); err == nil {
		t.Fatal("the database let a chat that had a reader take a note")
	}
}

func TestAChatIsOwnerOnlyBeforeNotesGoIn(t *testing.T) {
	m := newMemoryEnv(t)
	note := m.remember(m.owner, shortAnswers)
	conv := m.owner.createBare(m.ws, allDefaults)
	if err := m.mem.Take(t.Context(), m.chatOf(m.owner, conv), true); err != nil {
		t.Fatal(err)
	}
	if m.count(`SELECT count(*) FROM conversation_memory_notes`) != 0 {
		t.Fatal("a chat others may be given took a note")
	}
	if _, err := m.db.Exec(`INSERT INTO conversation_memory_notes (conversation_id, position, note_id, note_version, text) VALUES (?, 0, ?, 1, 'x')`, conv.ID, note.ID); err == nil {
		t.Fatal("the database let a chat that isn't owner-only take a note")
	}

	chat := m.owner.createBare(m.ws, allDefaults)
	var marked, taken int
	m.rt.onSubmit = func() {
		marked = m.count(`SELECT owner_only_content FROM conversations WHERE id = ?`, chat.ID)
		taken = m.count(`SELECT count(*) FROM conversation_memory_notes WHERE conversation_id = ?`, chat.ID)
	}
	m.send(m.owner, chat)
	if marked != 1 || taken != 1 {
		t.Fatalf("when the message left, owner-only was %d and the notes were %d", marked, taken)
	}
}

func TestAChatWithNotesIsNeverSharedOrCopied(t *testing.T) {
	m := newMemoryEnv(t)
	reader := m.invite(m.owner, m.ws, "reader@example.com")
	m.remember(m.owner, shortAnswers)
	chat := m.started(m.owner, allDefaults)
	for _, role := range []string{"viewer", "participant"} {
		if rec := m.owner.do(http.MethodPut, path(m.ws, fmt.Sprintf("/%d/members/%d", chat.ID, reader.id)), map[string]any{"role": role}); rec.Code != http.StatusConflict {
			t.Fatalf("sharing as %s = %d %s", role, rec.Code, rec.Body.String())
		}
	}
	m.owner.expect(http.StatusOK, http.MethodDelete, memoryPath(m.ws, "/notes"), nil)
	if rec := m.owner.do(http.MethodPut, path(m.ws, fmt.Sprintf("/%d/members/%d", chat.ID, reader.id)), map[string]any{"role": "viewer"}); rec.Code != http.StatusConflict {
		t.Fatalf("sharing once the notes are gone = %d: the replies may still repeat them", rec.Code)
	}
	reader.expect(http.StatusNotFound, http.MethodGet, path(m.ws, fmt.Sprintf("/%d/memory", chat.ID)), nil)

	m.exec(`DROP TRIGGER conversation_members_refuse_owner_only_content`)
	m.exec(`DROP TRIGGER conversation_memory_ends_with_company`)
	plain := m.owner.create(m.ws, nil)
	for conv, want := range map[int64]int{chat.ID: http.StatusConflict, plain.ID: http.StatusCreated} {
		m.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, conv, reader.id)
		agent := int64(m.count(`SELECT agent_id FROM conversations WHERE id = ?`, conv))
		m.rt.rawEntries = map[int64][]json.RawMessage{agent: {json.RawMessage(`{"id":1,"kind":"taskto.input","data":{"v":1,"author":1},"model":[{"role":"user","content":"hello"}]}`)}}
		if rec := reader.do(http.MethodPost, path(m.ws, fmt.Sprintf("/%d/copy", conv)), struct{}{}); rec.Code != want {
			t.Errorf("a reader's copy of chat %d = %d %s, want %d", conv, rec.Code, rec.Body.String(), want)
		}
	}
}

func TestACodingAgentAndAPersonsComputerGetNoNotes(t *testing.T) {
	m := newMemoryEnv(t)
	m.remember(m.owner, shortAnswers)
	for name, model := range map[string]agentrt.ModelRef{"a coding agent": {Provider: "cli-claude", ModelID: "default"}, "a computer": onComputerOf(m.owner.id)} {
		conv := m.owner.createBare(m.ws, map[string]any{"defaults": "all", "model": moveTo(model, false)})
		m.send(m.owner, conv)
		in := m.lastSent(conv.agentIDForTest(t, m.env))
		if got := m.modelOf(conv); got.Provider != model.Provider {
			t.Fatalf("%s: the chat runs on %+v", name, got)
		}
		if !slices.Contains(in.HiddenTools, memoryTool) || in.Memory == nil || *in.Memory {
			t.Errorf("%s was sent %+v", name, in)
		}
		if m.count(`SELECT memory_taken FROM conversations WHERE id = ?`, conv.ID) != 1 || m.ownerOnly(conv) {
			t.Errorf("%s: the first message didn't settle that the chat has no notes", name)
		}
		m.owner.expect(http.StatusOK, http.MethodPut, path(m.ws, fmt.Sprintf("/%d/model", conv.ID)), moveTo(defaultModel, false))
		m.send(m.owner, conv)
		if got := m.given(m.owner, conv); got != "" || len(m.startedWith(m.owner, conv)) != 0 {
			t.Errorf("%s got %q", name, got)
		}
	}
	if mine := m.started(m.owner, allDefaults); m.given(m.owner, mine) == "" {
		t.Fatal("a chat on the server's model has no notes: the test proves nothing")
	}
}

func TestNotesBelongToOnePersonOnATeamAgent(t *testing.T) {
	m := newMemoryEnv(t)
	member := m.invite(m.owner, m.ws, "member@example.com")
	m.turn(member, true)
	profile := m.agentProfile(m.ws, m.owner.id, "workspace")
	with := map[string]any{"defaults": "all", "agent_id": profile}
	for who, text := range map[*client]string{m.owner: "The owner's note", member: "The member's note"} {
		id := m.propose(who, who.createBare(m.ws, with), text)
		if p := decode[memory.Proposal](t, who.expect(http.StatusOK, http.MethodGet, proposalPath(m.ws, id, ""), nil)); p.Agent == nil || p.Agent.ID != profile || *p.Text != text {
			t.Fatalf("proposal %+v", p)
		}
		if n := m.approve(who, id, text, text, true); n.Agent == nil || n.Agent.ID != profile {
			t.Fatalf("note %+v", n)
		}
	}
	if got := m.given(m.owner, m.started(m.owner, with)); !strings.Contains(got, "The owner's note") || strings.Contains(got, "member") {
		t.Fatalf("the owner's chat got %q", got)
	}
	if got := m.given(member, m.started(member, with)); !strings.Contains(got, "The member's note") || strings.Contains(got, "owner") {
		t.Fatalf("the member's chat got %q", got)
	}
	if got := m.given(m.owner, m.started(m.owner, allDefaults)); got != "" {
		t.Fatalf("a chat without the agent got %q", got)
	}
	m.exec(`DELETE FROM agent_profiles WHERE id = ?`, profile)
	if notes := m.of(m.owner).Notes; len(notes) != 0 {
		t.Fatalf("a deleted agent's notes became %+v", notes)
	}
}

func TestAnotherPersonReachesNoneOfThem(t *testing.T) {
	m := newMemoryEnv(t)
	member := m.invite(m.owner, m.ws, "member@example.com")
	m.turn(member, true)
	note := m.remember(m.owner, shortAnswers)
	conv := m.owner.createBare(m.ws, allDefaults)
	id := m.propose(m.owner, conv, "Works in Lisbon")
	if got := m.of(member).Notes; len(got) != 0 {
		t.Fatalf("a member reads %+v", got)
	}
	one := fmt.Sprintf("/notes/%d", note.ID)
	member.expect(http.StatusNotFound, http.MethodPut, memoryPath(m.ws, one), map[string]any{"text": "Mine", "version": 1})
	member.expect(http.StatusNotFound, http.MethodDelete, memoryPath(m.ws, one+"?version=1"), nil)
	member.expect(http.StatusOK, http.MethodDelete, memoryPath(m.ws, "/notes"), nil)
	member.expect(http.StatusNotFound, http.MethodGet, proposalPath(m.ws, id, ""), nil)
	member.expect(http.StatusNotFound, http.MethodPost, proposalPath(m.ws, id, "/approve"), map[string]any{"proposed": "Works in Lisbon", "text": "Works in Lisbon"})
	member.expect(http.StatusNotFound, http.MethodPost, proposalPath(m.ws, id, "/refuse"), nil)
	other := m.workspace(member)
	m.owner.expect(http.StatusNotFound, http.MethodGet, memoryPath(other, ""), nil)
	m.owner.expect(http.StatusNotFound, http.MethodPut, memoryPath(other, ""), map[string]any{"enabled": true})
	if got := m.of(m.owner).Notes; len(got) != 1 || got[0].Text != shortAnswers {
		t.Fatalf("the owner's notes are %+v", got)
	}
}

func TestOnlyThePersonsOwnBrowserSessionChangesMemory(t *testing.T) {
	m := newMemoryEnv(t)
	note := m.remember(m.owner, shortAnswers)
	id := m.propose(m.owner, m.owner.createBare(m.ws, allDefaults), "Works in Lisbon")
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPut, memoryPath(m.ws, ""), map[string]any{"enabled": false}},
		{http.MethodPut, memoryPath(m.ws, fmt.Sprintf("/notes/%d", note.ID)), map[string]any{"text": "Other", "version": 1}},
		{http.MethodDelete, memoryPath(m.ws, fmt.Sprintf("/notes/%d?version=1", note.ID)), nil},
		{http.MethodDelete, memoryPath(m.ws, "/notes"), nil},
		{http.MethodPost, proposalPath(m.ws, id, "/approve"), map[string]any{"proposed": "Works in Lisbon", "text": "Works in Lisbon"}},
		{http.MethodPost, proposalPath(m.ws, id, "/refuse"), nil},
	} {
		if rec := m.withToken(m.owner, c.method, c.path, c.body); rec.Code != http.StatusForbidden && rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s with a token = %d %s", c.method, c.path, rec.Code, rec.Body.String())
		}
	}
	if got := m.of(m.owner); !got.Enabled || len(got.Notes) != 1 || got.Notes[0].Version != 1 {
		t.Fatalf("a token changed %+v", got)
	}
}

func TestLeavingTheWorkspaceRemovesTheMemory(t *testing.T) {
	m := newMemoryEnv(t)
	member := m.invite(m.owner, m.ws, "member@example.com")
	m.turn(member, true)
	m.remember(member, shortAnswers)
	conv := member.createBare(m.ws, allDefaults)
	m.propose(member, conv, "Works in Lisbon")
	chat := m.started(member, allDefaults)
	m.owner.expect(http.StatusNoContent, http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/members/%d", m.ws, member.id), nil)
	for _, table := range []string{"memory_settings", "memory_notes", "memory_proposals"} {
		if n := m.count(`SELECT count(*) FROM `+table+` WHERE user_id = ?`, member.id); n != 0 {
			t.Errorf("%d rows of %s outlived the membership", n, table)
		}
	}
	if m.count(`SELECT count(*) FROM conversation_memory_notes WHERE text IS NOT NULL`) != 0 {
		t.Error("a chat kept a former member's note")
	}
	m.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, m.ws, member.id)
	if got := m.of(member); got.Enabled || len(got.Notes) != 0 || m.given(member, chat) != "" {
		t.Fatalf("a person who came back found %+v", got)
	}
}

func TestAnAccountThatIsOffGivesNoNotes(t *testing.T) {
	m := newMemoryEnv(t)
	member := m.invite(m.owner, m.ws, "member@example.com")
	m.turn(member, true)
	m.remember(member, shortAnswers)
	chat := m.started(member, allDefaults)
	m.exec(`UPDATE users SET disabled_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, member.id)
	if got := m.given(member, chat); got != "" {
		t.Fatalf("a disabled account's chat got %q", got)
	}
}

func TestMemoryHasRoomForAFewShortNotes(t *testing.T) {
	m := newMemoryEnv(t)
	conv := m.owner.createBare(m.ws, allDefaults)
	for i := range 5 {
		m.propose(m.owner, conv, fmt.Sprintf("Fact %d", i))
	}
	if _, err := m.mem.Propose(t.Context(), m.chatOf(m.owner, conv), "One more"); !errors.Is(err, memory.ErrTooMany) {
		t.Fatalf("a sixth waiting note = %v", err)
	}
	insert := func(n int, text string) {
		for range n {
			m.exec(`INSERT INTO memory_notes (workspace_id, user_id, text) VALUES (?, ?, ?)`, m.ws, m.owner.id, text)
		}
	}
	other := m.owner.createBare(m.ws, allDefaults)
	waiting := m.propose(m.owner, other, shortAnswers)
	insert(memory.MaxNotes, "x")
	m.owner.expectCode(http.StatusConflict, "memory_full", http.MethodPost, proposalPath(m.ws, waiting, "/approve"), map[string]any{"proposed": shortAnswers, "text": shortAnswers})
	if _, err := m.mem.Propose(t.Context(), m.chatOf(m.owner, other), "One more"); !errors.Is(err, memory.ErrFull) {
		t.Fatalf("proposing into a full memory = %v", err)
	}
	m.exec(`DELETE FROM memory_notes`)
	insert(4, strings.Repeat("日", memory.MaxText))
	insert(4, strings.Repeat("a", memory.MaxText))
	if _, err := m.mem.Propose(t.Context(), m.chatOf(m.owner, other), strings.Repeat("a", 300)); !errors.Is(err, memory.ErrFull) {
		t.Fatalf("proposing past the size limit = %v", err)
	}
}

func TestASecretIsNeverSavedAsANote(t *testing.T) {
	m := newMemoryEnv(t)
	secret := "the key is gh" + "p_" + strings.Repeat("a1B2", 9)
	conv := m.owner.createBare(m.ws, allDefaults)
	if _, err := m.mem.Propose(t.Context(), m.chatOf(m.owner, conv), secret); !errors.Is(err, memory.ErrSecret) {
		t.Fatalf("proposing a key = %v", err)
	}
	id := m.propose(m.owner, conv, shortAnswers)
	rec := m.owner.expect(http.StatusUnprocessableEntity, http.MethodPost, proposalPath(m.ws, id, "/approve"), map[string]any{"proposed": shortAnswers, "text": secret})
	note := m.approve(m.owner, id, shortAnswers, shortAnswers, false)
	again := m.owner.expect(http.StatusUnprocessableEntity, http.MethodPut, memoryPath(m.ws, fmt.Sprintf("/notes/%d", note.ID)), map[string]any{"text": secret, "version": 1})
	if strings.Contains(rec.Body.String()+again.Body.String(), "a1B2") {
		t.Fatal("a refusal repeats the key")
	}
}

func TestOnlyTheSwitchIsAudited(t *testing.T) {
	m := newMemoryEnv(t)
	m.turn(m.owner, true)
	m.remember(m.owner, shortAnswers)
	m.turn(m.owner, false)
	want := []string{
		fmt.Sprintf(`actor=%d workspace=%d user=%d {"on":true}`, m.owner.id, m.ws, m.owner.id),
		fmt.Sprintf(`actor=%d workspace=%d user=%d {"on":false}`, m.owner.id, m.ws, m.owner.id),
	}
	if got := m.auditRows("memory_switched"); !slices.Equal(got, want) {
		t.Fatalf("audit rows %q", got)
	}
	if m.count(`SELECT count(*) FROM audit_events WHERE details LIKE '%short%'`) != 0 {
		t.Fatal("a note is in the audit log")
	}
	member := m.invite(m.owner, m.ws, "member@example.com")
	m.withToken(member, http.MethodPut, memoryPath(m.ws, ""), map[string]any{"enabled": true})
	if len(m.auditRows("memory_switched")) != 2 {
		t.Fatal("a refused switch was recorded")
	}
}

func TestEveryTurnChecksThatTheChatIsStillPrivate(t *testing.T) {
	m := newMemoryEnv(t)
	reader := m.invite(m.owner, m.ws, "reader@example.com")
	m.remember(m.owner, shortAnswers)
	m.exec(`DROP TRIGGER conversation_memory_ends_with_company`)
	m.exec(`DROP TRIGGER conversation_members_refuse_owner_only_content`)
	const company = "a chat a reader came into some other way"
	for name, change := range map[string]func(id int64){
		company: func(id int64) {
			m.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, id, reader.id)
		},
		"a chat that isn't owner-only any more": func(id int64) {
			m.exec(`UPDATE conversations SET owner_only_content = 0 WHERE id = ?`, id)
		},
	} {
		chat := m.started(m.owner, allDefaults)
		if m.given(m.owner, chat) == "" {
			t.Fatalf("%s: no notes at the start", name)
		}
		pending := m.propose(m.owner, chat, "Works in Porto")
		change(chat.ID)
		if got := m.given(m.owner, chat); got != "" {
			t.Errorf("%s still gets %q", name, got)
		}
		if name == company {
			m.owner.expect(http.StatusForbidden, http.MethodPost, proposalPath(m.ws, pending, "/approve"),
				map[string]any{"proposed": "Works in Porto", "text": "Works in Porto", "agent_only": false})
		}
	}
}

func (m *memoryEnv) withToken(c *client, method, path string, body any) *httptest.ResponseRecorder {
	m.t.Helper()
	made := decode[struct {
		Secret string `json:"token"`
	}](m.t, c.expect(http.StatusCreated, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/tokens", m.ws), map[string]any{"name": "agent"}))
	raw, err := json.Marshal(body)
	if err != nil {
		m.t.Fatal(err)
	}
	r := httptest.NewRequest(method, path, bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+made.Secret)
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.AddCookie(c.cookie)
	rec := httptest.NewRecorder()
	auth.AcceptTokens(m.h).ServeHTTP(rec, r)
	return rec
}

func TestTheMemoryListsAreNeverNil(t *testing.T) {
	m := newMemoryEnv(t)
	conv := m.owner.createBare(m.ws, allDefaults)
	empty, err := m.mem.Get(t.Context(), memory.Person{Workspace: m.ws, User: m.owner.id})
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, empty)
	notes, err := m.mem.InChat(t.Context(), m.chatOf(m.owner, conv))
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, notes)
}

func TestProposedNotesWaitInTheirChatUntilEachIsAnswered(t *testing.T) {
	m := newMemoryEnv(t)
	other := m.invite(m.owner, m.ws, "other@example.com")
	conv := m.owner.createBare(m.ws, allDefaults)
	first, second := m.propose(m.owner, conv, "Likes short answers"), m.propose(m.owner, conv, "Writes in Portuguese")
	waits := func(c *client) []waiting.Item { return m.waitsFor(waiting.KindMemory, m.ws, c.id).Items }
	got := waits(m.owner)
	if len(got) != 1 || got[0].Count != 2 || got[0].Target != waiting.Chat(conv.ID) || got[0].Since == nil || got[0].Until != nil || got[0].CreatedAt != conv.CreatedAt {
		t.Fatalf("proposed: %+v", got)
	}
	if got := waits(other); len(got) != 0 {
		t.Fatalf("another member was told %+v", got)
	}
	m.turn(m.owner, false)
	if got := waits(m.owner); len(got) != 0 {
		t.Fatalf("with memory off: %+v", got)
	}
	m.turn(m.owner, true)
	for name, step := range map[string][2]string{
		"archived":     {`UPDATE conversations SET archived_at = '2026-01-01' WHERE id = ?`, `UPDATE conversations SET archived_at = NULL WHERE id = ?`},
		"in the trash": {`UPDATE conversations SET trashed_at = 1 WHERE id = ?`, `UPDATE conversations SET trashed_at = NULL WHERE id = ?`},
	} {
		if _, err := m.db.Exec(step[0], conv.ID); err != nil {
			t.Fatal(err)
		}
		if got := waits(m.owner); len(got) != 0 {
			t.Errorf("%s: %+v", name, got)
		}
		if _, err := m.db.Exec(step[1], conv.ID); err != nil {
			t.Fatal(err)
		}
	}
	m.approve(m.owner, first, "Likes short answers", "Likes short answers", false)
	if got := waits(m.owner); len(got) != 1 || got[0].Count != 1 {
		t.Fatalf("one answered: %+v", got)
	}
	m.owner.expect(http.StatusOK, http.MethodPost, proposalPath(m.ws, second, "/refuse"), map[string]any{})
	if got := waits(m.owner); len(got) != 0 {
		t.Fatalf("both answered: %+v", got)
	}
}
