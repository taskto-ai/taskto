package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/memory"
	"taskto.ai/taskto/internal/providers"
)

func (f *childEnv) withNotes() {
	f.t.Helper()
	mem := memory.New(f.db)
	ws, parent := f.p.Workspace, f.p.Conversation
	f.owner.expect(http.StatusOK, http.MethodPut, memoryPath(ws, ""), map[string]any{"enabled": true})
	f.exec(`UPDATE conversations SET memory_ok = 1 WHERE id = ?`, parent)
	id, err := mem.Propose(f.t.Context(), memory.Chat{Person: memory.Person{Workspace: ws, User: f.p.User}, Conversation: parent}, shortAnswers)
	if err != nil {
		f.t.Fatal(err)
	}
	f.owner.expect(http.StatusOK, http.MethodPost, proposalPath(ws, id, "/approve"), map[string]any{"proposed": shortAnswers, "text": shortAnswers})
}

func (f *childEnv) childChat(id int64) Conversation {
	f.t.Helper()
	var c Conversation
	if err := f.db.QueryRow(`SELECT id, workspace_id FROM conversations WHERE origin = 'child:' || ?`, id).Scan(&c.ID, &c.WorkspaceID); err != nil {
		f.t.Fatal(err)
	}
	return c
}

func (f *childEnv) sharing(conv int64, reader *client, want int) {
	f.t.Helper()
	f.owner.expect(want, http.MethodPut, path(f.p.Workspace, fmt.Sprintf("/%d/members/%d", conv, reader.id)), map[string]any{"role": "viewer"})
}

func TestAChildOfAChatWithNotesIsItsOwnersAlone(t *testing.T) {
	f := newChildEnv(t)
	reader := f.invite(f.owner, f.p.Workspace, "reader@example.com")
	f.withNotes()
	f.delegate()
	id := f.open("a")
	f.tick()
	f.expect(id, "running")
	f.sharing(f.p.Conversation, reader, http.StatusConflict)
	f.sharing(f.childChat(id).ID, reader, http.StatusConflict)
}

func TestNotesNeverGoIntoAChatThatAlreadyHasAChild(t *testing.T) {
	f := newChildEnv(t)
	reader := f.invite(f.owner, f.p.Workspace, "reader@example.com")
	f.exec(`UPDATE conversations SET memory_ok = 1 WHERE id = ?`, f.p.Conversation)
	f.delegate()
	id := f.open("a")
	f.tick()
	f.expect(id, "running")
	f.withNotes()
	f.delegate()
	if f.count(`SELECT count(*) FROM conversation_memory_notes`) != 0 {
		t.Fatal("a chat took notes after its first message, with a child open")
	}
	f.sharing(f.childChat(id).ID, reader, http.StatusOK)
}

func TestAChatThatLinksOneWithNotesIsItsOwnersAlone(t *testing.T) {
	m := newMemoryEnv(t)
	reader := m.invite(m.owner, m.ws, "reader@example.com")
	m.remember(m.owner, shortAnswers)
	source := m.started(m.owner, allDefaults)
	m.rt.mu.Lock()
	m.rt.replies = map[int64][]agentrt.Message{source.agentIDForTest(t, m.env): {{Role: "assistant", Text: "Since you prefer short answers: yes"}}}
	m.rt.mu.Unlock()
	link := func(from Conversation) SendReply {
		return decode[SendReply](t, m.owner.expect(http.StatusAccepted, http.MethodPost, path(m.ws, fmt.Sprintf("/%d/messages", from.ID)),
			map[string]any{"content": fmt.Sprintf("go on from /w/%d/conversations/%d", m.ws, source.ID)}))
	}
	current := m.owner.createBare(m.ws, nil)
	if reply := link(current); len(reply.Skipped) != 0 || !strings.Contains(m.lastSent(current.agentIDForTest(t, m.env)).Content, "Since you prefer") {
		t.Fatalf("the link was skipped: %+v", reply)
	}
	if !m.ownerOnly(current) {
		t.Error("a chat that holds another's text with notes isn't marked")
	}
	if rec := m.owner.do(http.MethodPut, path(m.ws, fmt.Sprintf("/%d/members/%d", current.ID, reader.id)), map[string]any{"role": "viewer"}); rec.Code != http.StatusConflict {
		t.Errorf("sharing it = %d", rec.Code)
	}

	held := m.owner.createBare(m.ws, allDefaults)
	m.exec(`CREATE TRIGGER refuse_mark BEFORE UPDATE OF owner_only_content ON conversations WHEN NEW.id = ` + fmt.Sprint(held.ID) + ` BEGIN SELECT RAISE(IGNORE); END`)
	body := map[string]any{"content": fmt.Sprintf("go on from /w/%d/conversations/%d", m.ws, source.ID)}
	sent := m.submitted()
	m.owner.expectCode(http.StatusConflict, "conversation_busy", http.MethodPost, path(m.ws, fmt.Sprintf("/%d/messages", held.ID)), body)
	if m.submitted() != sent {
		t.Fatal("a chat that couldn't be marked got the text")
	}
	m.exec(`DROP TRIGGER refuse_mark`)
	if link(held); !strings.Contains(m.given(m.owner, held), shortAnswers) {
		t.Error("the refused message used up the chat's one chance to get its notes")
	}
}

func TestAChatThatStartsFromASuggestionNeverTakesNotes(t *testing.T) {
	for name, readerLeaves := range map[string]bool{"while its author reads the chat": false, "when its author leaves as it is sent": true} {
		t.Run(name, func(t *testing.T) {
			m := newMemoryEnv(t)
			reader := m.invite(m.owner, m.ws, "reader@example.com")
			m.remember(m.owner, shortAnswers)
			conv := m.owner.createBare(m.ws, allDefaults)
			one := func(rest string) string { return path(m.ws, fmt.Sprintf("/%d%s", conv.ID, rest)) }
			m.owner.expect(http.StatusOK, http.MethodPut, one(fmt.Sprintf("/members/%d", reader.id)), map[string]any{"role": "viewer"})
			suggested := decode[Suggestion](t, reader.expect(http.StatusCreated, http.MethodPost, one("/suggestions"), map[string]any{"content": "What do you know of them?"}))
			if readerLeaves {
				m.exec(`CREATE TRIGGER reader_leaves AFTER DELETE ON conversation_suggestions BEGIN DELETE FROM conversation_members WHERE conversation_id = OLD.conversation_id; END`)
			}
			m.owner.expect(http.StatusAccepted, http.MethodPost, one(fmt.Sprintf("/suggestions/%d/send", suggested.ID)), map[string]any{})
			if left := m.count(`SELECT count(*) FROM conversation_members`) == 0; left != readerLeaves {
				t.Fatalf("the reader left: %v", left)
			}
			in := m.lastSent(conv.agentIDForTest(t, m.env))
			if in.Memory == nil || *in.Memory || m.ownerOnly(conv) || m.count(`SELECT count(*) FROM conversation_memory_notes`) != 0 {
				t.Fatalf("a suggested first message took notes: %+v", in)
			}
			m.send(m.owner, conv)
			if in := m.lastSent(conv.agentIDForTest(t, m.env)); in.Memory == nil || *in.Memory || strings.Contains(m.given(m.owner, conv), shortAnswers) {
				t.Fatalf("the next message took them: %+v", in)
			}
		})
	}
}

func TestARefusedNoteStaysInItsOwnChat(t *testing.T) {
	m := newMemoryEnv(t)
	const refused = "Likes the colour green"
	source := m.owner.createBare(m.ws, allDefaults)
	agent := source.agentIDForTest(t, m.env)
	id := m.propose(m.owner, source, refused)
	m.owner.expect(http.StatusOK, http.MethodPost, proposalPath(m.ws, id, "/refuse"), nil)
	m.rt.mu.Lock()
	m.rt.rawEntries = map[int64][]json.RawMessage{agent: {json.RawMessage(`{"id":3,"kind":"pi.generation","model":[{"role":"assistant","content":[{"type":"text","text":"Noted."},{"type":"toolCall","id":"t","name":"propose_memory","arguments":{"text":"` + refused + `"}}]}]}`)}}
	m.rt.replies = map[int64][]agentrt.Message{agent: {{Role: "assistant", Text: "Noted."}}}
	m.rt.mu.Unlock()

	for _, conv := range []Conversation{m.owner.createBare(m.ws, allDefaults), m.owner.createBare(m.ws, nil)} {
		m.owner.expect(http.StatusAccepted, http.MethodPost, path(m.ws, fmt.Sprintf("/%d/messages", conv.ID)),
			map[string]any{"content": fmt.Sprintf("go on from /w/%d/conversations/%d", m.ws, source.ID)})
		in := m.lastSent(conv.agentIDForTest(t, m.env))
		if !strings.Contains(in.Content, "Noted.") {
			t.Fatalf("the link gave nothing: %q", in.Content)
		}
		if raw, _ := json.Marshal(in); strings.Contains(string(raw), "green") || strings.Contains(m.given(m.owner, conv), "green") {
			t.Fatalf("another chat got a refused note: %s", raw)
		}
	}
	if text, err := m.svc.OwnTranscript(t.Context(), m.ws, m.owner.id, source.ID); err != nil || strings.Contains(text, "green") {
		t.Fatalf("what another chat's agent reads = %q, %v", text, err)
	}
	for table, column := range map[string]string{"memory_proposals": "text", "memory_notes": "text", "conversation_memory_notes": "text"} {
		if m.count(`SELECT count(*) FROM `+table+` WHERE `+column+` LIKE '%green%'`) != 0 {
			t.Errorf("%s keeps a refused note", table)
		}
	}
}

func TestDeletingAnAgentEndsTheNotesItProposed(t *testing.T) {
	m := newMemoryEnv(t)
	profile := m.agentProfile(m.ws, m.owner.id, "workspace")
	with := map[string]any{"defaults": "all", "agent_id": profile}
	conv := m.owner.createBare(m.ws, with)
	pending, answered := m.propose(m.owner, conv, shortAnswers), m.propose(m.owner, conv, "Works in Lisbon")
	general := m.propose(m.owner, m.owner.createBare(m.ws, allDefaults), "Works in Porto")
	m.owner.expect(http.StatusOK, http.MethodPost, proposalPath(m.ws, answered, "/refuse"), nil)
	if _, err := m.db.Exec(`UPDATE memory_proposals SET agent_profile_id = NULL WHERE id = ?`, pending); err == nil {
		t.Fatal("a waiting proposal lost its agent")
	}
	m.exec(`DELETE FROM agent_profiles WHERE id = ?`, profile)

	m.owner.expect(http.StatusNotFound, http.MethodGet, proposalPath(m.ws, pending, ""), nil)
	for _, only := range []bool{true, false} {
		m.owner.expect(http.StatusNotFound, http.MethodPost, proposalPath(m.ws, pending, "/approve"),
			map[string]any{"proposed": shortAnswers, "text": shortAnswers, "agent_only": only})
	}
	if notes := m.of(m.owner).Notes; len(notes) != 0 {
		t.Fatalf("a proposal of a deleted agent became %+v", notes)
	}
	if got := decode[memory.Proposal](t, m.owner.expect(http.StatusOK, http.MethodGet, proposalPath(m.ws, answered, ""), nil)); got.State != memory.Refused || got.Agent != nil {
		t.Fatalf("the answered one is %+v", got)
	}
	m.approve(m.owner, general, "Works in Porto", "Works in Porto", false)
}

func TestAStaleConfirmationNeverDeletesAnEditedNote(t *testing.T) {
	m := newMemoryEnv(t)
	note := m.remember(m.owner, shortAnswers)
	one := memoryPath(m.ws, fmt.Sprintf("/notes/%d", note.ID))
	m.owner.expect(http.StatusOK, http.MethodPut, one, map[string]any{"text": "Prefers tables", "version": 1})
	m.owner.expectCode(http.StatusConflict, "memory_changed", http.MethodDelete, one+"?version=1", nil)
	for _, query := range []string{"", "?version=", "?version=0", "?version=x"} {
		m.owner.expect(http.StatusBadRequest, http.MethodDelete, one+query, nil)
	}
	if got := m.of(m.owner).Notes; len(got) != 1 || got[0].Text != "Prefers tables" {
		t.Fatalf("notes %+v", got)
	}
	m.owner.expect(http.StatusOK, http.MethodDelete, one+"?version=2", nil)
	if got := m.of(m.owner).Notes; len(got) != 0 {
		t.Fatalf("notes %+v", got)
	}
}

func (m *memoryEnv) continued(conv Conversation, model agentrt.ModelRef) agentrt.ContinueBody {
	m.t.Helper()
	m.owner.expect(http.StatusAccepted, http.MethodPost, path(m.ws, fmt.Sprintf("/%d/continue", conv.ID)), m.continueBody(model.Provider, model.ModelID, 7))
	m.rt.mu.Lock()
	defer m.rt.mu.Unlock()
	return m.rt.continueBodies[len(m.rt.continueBodies)-1]
}

func TestAContinuationOffersTheToolOnlyWhereItMayRun(t *testing.T) {
	m := newMemoryEnv(t)
	mine := onComputerOf(m.owner.id)
	m.runnable = append(m.runnable, providers.Choice{Provider: mine.Provider, Name: "laptop", Scope: providers.ScopeComputer, Models: []providers.ModelChoice{{ID: mine.ModelID}}})
	m.remember(m.owner, shortAnswers)
	conv := m.started(m.owner, allDefaults)
	if in := m.lastSent(conv.agentIDForTest(t, m.env)); slices.Contains(in.HiddenTools, memoryTool) || in.Memory == nil || !*in.Memory {
		t.Fatalf("the person's own chat was sent %+v", in)
	}
	if got := m.continued(conv, mine); !slices.Contains(got.HiddenTools, memoryTool) || got.DeniedClasses == nil || got.Memory == nil || *got.Memory {
		t.Errorf("on a computer's model: %+v", got)
	}
	if got := m.continued(conv, defaultModel); slices.Contains(got.HiddenTools, memoryTool) || got.DeniedClasses == nil || got.Memory == nil || !*got.Memory {
		t.Errorf("back on the server's model: %+v", got)
	}
	m.turn(m.owner, false)
	if got := m.continued(conv, defaultModel); !slices.Contains(got.HiddenTools, memoryTool) || *got.Memory {
		t.Errorf("with memory off: %+v", got)
	}
}

func TestAChatThatReadMailIsNoLongerOfferedTheTool(t *testing.T) {
	m := newMemoryEnv(t)
	m.remember(m.owner, shortAnswers)
	conv := m.started(m.owner, allDefaults)
	agent := conv.agentIDForTest(t, m.env)
	if slices.Contains(m.lastSent(agent).HiddenTools, memoryTool) {
		t.Fatal("not offered before any mail was read: the test proves nothing")
	}
	m.exec(`UPDATE conversations SET owner_only_content = 1, account_content = 1 WHERE id = ?`, conv.ID)
	m.send(m.owner, conv)
	if in := m.lastSent(agent); !slices.Contains(in.HiddenTools, memoryTool) || in.Memory == nil || !*in.Memory {
		t.Errorf("the next message was sent %+v", in)
	}
	if got := m.continued(conv, defaultModel); !slices.Contains(got.HiddenTools, memoryTool) {
		t.Errorf("a continued reply: %+v", got)
	}
}

func TestTheAgentRuntimeIsToldWhetherAChatHasNotes(t *testing.T) {
	m := newMemoryEnv(t)
	sent := func(conv Conversation) bool {
		in := m.lastSent(conv.agentIDForTest(t, m.env))
		if in.Memory == nil {
			t.Fatal("a message left without saying")
		}
		return *in.Memory
	}
	if sent(m.started(m.owner, allDefaults)) {
		t.Error("a chat with no notes")
	}
	m.remember(m.owner, shortAnswers)
	chat := m.started(m.owner, allDefaults)
	if !sent(chat) || sent(m.started(m.owner, nil)) {
		t.Error("only a chat that got notes has them")
	}
	m.turn(m.owner, false)
	m.send(m.owner, chat)
	if sent(chat) {
		t.Error("memory is off")
	}
	m.turn(m.owner, true)
	m.send(m.owner, chat)
	if !sent(chat) {
		t.Error("memory is on again")
	}
}

func TestATurnOfAnAppIsNeverOfferedTheTool(t *testing.T) {
	m := newMemoryEnv(t)
	for name, start := range map[string]Start{
		"an app, as the server starts it": {Origin: Origin{Kind: "app", Key: "app:1"}},
		"a routine":                       {Tools: true, Origin: Origin{Kind: "routine", Key: "routine:1"}},
	} {
		start.Workspace, start.User, start.Prompt = m.ws, m.owner.id, "go"
		started, err := m.svc.Start(context.Background(), start)
		if err != nil {
			t.Fatal(err)
		}
		in := m.lastSent(started.Conversation.agentIDForTest(t, m.env))
		if !slices.Contains(in.HiddenTools, memoryTool) || in.DeniedClasses == nil || in.Memory != nil {
			t.Errorf("%s was sent %+v", name, in)
		}
		if _, err := m.mem.Propose(t.Context(), m.chatOf(m.owner, started.Conversation), shortAnswers); !errors.Is(err, memory.ErrNotHere) {
			t.Errorf("%s proposed: %v", name, err)
		}
	}
}
