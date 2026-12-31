package agenttools

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/memory"
	"taskto.ai/taskto/internal/providers"
)

func (w *world) memoryOn(conv int64) {
	w.t.Helper()
	w.exec(`UPDATE conversations SET memory_ok = 1 WHERE id = ?`, conv)
	w.exec(`INSERT OR REPLACE INTO memory_settings (workspace_id, user_id, enabled) SELECT workspace_id, owner_id, 1 FROM conversations WHERE id = ?`, conv)
}

func (w *world) proposals() int64 {
	return w.insert(`SELECT count(*) FROM memory_proposals`)
}

func (w *world) memoryRequest(authorization, provider string) (int, string) {
	w.t.Helper()
	r := httptest.NewRequest(http.MethodGet, MemoryPath, nil)
	r.Header.Set("Authorization", authorization)
	if provider != "" {
		r.Header.Set(ModelProviderHeader, provider)
	}
	rec := httptest.NewRecorder()
	w.tools.ServeMemory(rec, r)
	var out struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		w.t.Fatal(err)
	}
	return rec.Code, out.Text
}

func TestTheAgentOnlyProposesANote(t *testing.T) {
	w := newWorld(t)
	w.memoryOn(w.aliceConv)
	out := w.ok(w.aliceConv, "propose_memory", map[string]any{"text": "Prefers tables"})
	if out["needs_confirmation"] != true || out["proposal"] == nil || w.proposals() != 1 {
		t.Fatalf("proposing = %v", out)
	}
	if w.insert(`SELECT count(*) FROM memory_notes`) != 0 {
		t.Fatal("a proposal became a note")
	}
	if code, out := w.call(w.bobConv, "propose_memory", map[string]any{"text": "Prefers tables"}); code == http.StatusOK {
		t.Fatalf("a chat without memory proposed: %v", out)
	}
	w.exec(`UPDATE memory_settings SET enabled = 0`)
	if code, out := w.call(w.aliceConv, "propose_memory", map[string]any{"text": "Prefers lists"}); code != http.StatusConflict {
		t.Fatalf("with memory off = %d %v", code, out)
	}
}

func TestOnlyThePersonsOwnChatOnAServerModelProposesANote(t *testing.T) {
	w := newWorld(t)
	w.memoryOn(w.aliceConv)
	raw := json.RawMessage(`{"text":"Prefers tables"}`)
	own := Caller{Workspace: w.one, User: w.alice, Conversation: w.aliceConv, Chat: true}
	for name, change := range map[string]func(*Caller){
		"an access token":         func(c *Caller) { c.Token = "client" },
		"a coding agent":          func(c *Caller) { c.CLI = true },
		"a coding agent's turn":   func(c *Caller) { c.CLITurn = true },
		"a computer":              func(c *Caller) { c.OnComputer = true },
		"a computer's model":      func(c *Caller) { c.ComputerModel = true },
		"a connected assistant":   func(c *Caller) { c.Assistant = &Assistant{} },
		"a call that is no chat":  func(c *Caller) { c.Chat = false },
		"another person":          func(c *Caller) { c.User = w.bob },
		"no conversation":         func(c *Caller) { c.Conversation = 0 },
		"another person's chat":   func(c *Caller) { c.Conversation = w.bobConv },
		"another workspace's one": func(c *Caller) { c.Workspace = w.two },
	} {
		c := own
		change(&c)
		if _, err := w.tools.Call(t.Context(), c, "propose_memory", raw); err == nil {
			t.Errorf("%s proposed a note", name)
		}
	}
	if code, body := w.onModel(w.aliceConv, providers.ComputerProvider(w.alice, 9), "propose_memory", map[string]any{"text": "Prefers tables"}); code == http.StatusOK {
		t.Errorf("a computer's model proposed: %s", body)
	}
	routine := w.insert(`INSERT INTO conversations (workspace_id, owner_id, agent_id, origin_kind, origin) VALUES (?, ?, 90001, 'routine', 'routine:1') RETURNING id`, w.one, w.alice)
	shared := w.conversation(w.one, w.alice)
	w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, shared, w.bob)
	for name, conv := range map[string]int64{"a routine": routine, "a chat with a reader": shared} {
		w.memoryOn(conv)
		if code, out := w.call(conv, "propose_memory", map[string]any{"text": "Prefers tables"}); code == http.StatusOK {
			t.Errorf("%s proposed: %v", name, out)
		}
	}
	if w.proposals() != 0 {
		t.Fatal("a refused proposal was kept")
	}
	if _, err := w.tools.Call(t.Context(), own, "propose_memory", raw); err != nil {
		t.Fatalf("the person's own chat: %v", err)
	}
}

func TestNoToolTurnsMemoryOnOrChangesANote(t *testing.T) {
	for _, d := range Definitions() {
		if d.Name != "propose_memory" && strings.Contains(d.Name, "memory") {
			t.Errorf("%s: the agent may only propose a note", d.Name)
		}
		if strings.HasPrefix(d.Name, "update_my_settings") && strings.Contains(string(d.InputSchema), "memory") {
			t.Errorf("%s takes the memory switch", d.Name)
		}
	}
}

func TestNotesGoOnlyToTheServersModels(t *testing.T) {
	w := newWorld(t)
	w.memoryOn(w.aliceConv)
	w.exec(`INSERT INTO memory_notes (workspace_id, user_id, text) VALUES (?, ?, 'Prefers tables')`, w.one, w.alice)
	w.exec(`UPDATE conversations SET owner_only_content = 1 WHERE id = ?`, w.aliceConv)
	if err := memory.New(w.db).Take(t.Context(), memory.Chat{Person: memory.Person{Workspace: w.one, User: w.alice}, Conversation: w.aliceConv}, true); err != nil {
		t.Fatal(err)
	}
	bearer := "Bearer " + w.capability(w.aliceConv)
	if code, text := w.memoryRequest(bearer, "anthropic"); code != http.StatusOK || !strings.Contains(text, "Prefers tables") {
		t.Fatalf("a server model got %d %q", code, text)
	}
	for _, provider := range []string{"", "cli-claude", providers.CLIProviderPrefix + "codex", providers.ComputerProvider(w.alice, 9)} {
		if _, text := w.memoryRequest(bearer, provider); text != "" {
			t.Errorf("%q got %q", provider, text)
		}
	}
	if _, text := w.memoryRequest("Bearer "+w.capability(w.bobConv), "anthropic"); text != "" {
		t.Errorf("another chat got %q", text)
	}
	if code, text := w.memoryRequest("Bearer nonsense", "anthropic"); code == http.StatusOK || text != "" {
		t.Errorf("no capability got %d %q", code, text)
	}
	if _, err := w.db.Exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, w.aliceConv, w.bob); err == nil {
		t.Error("the database let a chat with notes be shared")
	}
}

func TestTheServerGivesNoNotesToAChatThatMayNotHaveThem(t *testing.T) {
	w := newWorld(t)
	w.exec(`DROP TRIGGER conversation_memory_ends_with_company`)
	w.exec(`DROP TRIGGER conversation_members_refuse_owner_only_content`)
	w.exec(`DROP TRIGGER conversations_fixed_identity`)
	w.exec(`INSERT INTO memory_notes (workspace_id, user_id, text) VALUES (?, ?, 'Prefers tables')`, w.one, w.alice)
	origin := func(kind string) func(int64) {
		return func(id int64) {
			w.exec(`UPDATE conversations SET origin_kind = ?, origin = ? WHERE id = ?`, kind, kind+":1", id)
		}
	}
	for name, change := range map[string]func(int64){
		"a child":   origin("child"),
		"a routine": origin("routine"),
		"an app":    origin("app"),
		"a shared chat": func(id int64) {
			w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, id, w.bob)
		},
		"a chat the person's defaults didn't start": func(id int64) { w.exec(`UPDATE conversations SET memory_ok = 0 WHERE id = ?`, id) },
		"a chat that isn't owner-only":              func(id int64) { w.exec(`UPDATE conversations SET owner_only_content = 0 WHERE id = ?`, id) },
		"a chat with memory off":                    func(int64) { w.exec(`UPDATE memory_settings SET enabled = 0`) },
	} {
		conv := w.conversation(w.one, w.alice)
		w.memoryOn(conv)
		w.exec(`UPDATE conversations SET owner_only_content = 1 WHERE id = ?`, conv)
		if err := memory.New(w.db).Take(t.Context(), memory.Chat{Person: memory.Person{Workspace: w.one, User: w.alice}, Conversation: conv}, true); err != nil {
			t.Fatal(err)
		}
		bearer := "Bearer " + w.capability(conv)
		if _, text := w.memoryRequest(bearer, "anthropic"); !strings.Contains(text, "Prefers tables") {
			t.Fatalf("%s: no notes before the change: the test proves nothing", name)
		}
		change(conv)
		if _, text := w.memoryRequest(bearer, "anthropic"); text != "" {
			t.Errorf("%s got %q", name, text)
		}
	}
}

func TestASearchThatQuotesAChatWithNotesMakesTheAskerItsOwnersAlone(t *testing.T) {
	w := newWorld(t)
	src := &fakeTranscripts{text: map[int64]string{}}
	w.tools.SetConversations(conversations.New(w.db, nil))
	w.tools.o.Search.SetConversations(src)
	noted := w.conversation(w.one, w.alice)
	src.text[w.insert(`SELECT agent_id FROM conversations WHERE id = ?`, noted)] = "the zanzibar trip, in short, as you prefer\n"
	w.memoryOn(noted)
	w.exec(`INSERT INTO memory_notes (workspace_id, user_id, text) VALUES (?, ?, 'Prefers short answers')`, w.one, w.alice)
	who := conversations.Principal{Conversation: noted, Workspace: w.one, User: w.alice}
	if marked, err := conversations.MarkOwnerOnly(t.Context(), w.db, who); err != nil || !marked {
		t.Fatalf("marking = %v, %v", marked, err)
	}
	if err := memory.New(w.db).Take(t.Context(), memory.Chat{Person: memory.Person{Workspace: w.one, User: w.alice}, Conversation: noted}, true); err != nil {
		t.Fatal(err)
	}
	out := fmt.Sprint(w.ok(w.aliceConv, "search_conversations", map[string]any{"query": "zanzibar"}))
	if !strings.Contains(out, "as you prefer") || !w.isOwnerOnly(w.aliceConv) {
		t.Fatalf("search gave %s, the asking chat marked %v", out, w.isOwnerOnly(w.aliceConv))
	}
}
