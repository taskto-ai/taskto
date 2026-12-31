package agenttools

import (
	"context"
	"net/http"
	"sync"
	"testing"

	"taskto.ai/taskto/internal/conversations"
)

func (w *world) share(conv, user int64, role string) {
	w.t.Helper()
	w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, ?, ?)`, conv, user, role, w.alice)
}

func TestNoToolRunsInAConversationOthersCanPostIn(t *testing.T) {
	w := newWorld(t)
	rec := &browserRecorder{}
	w.tools.o.Browser = rec
	w.share(w.aliceConv, w.bob, "participant")
	tools := map[string]any{
		"list_spaces":      map[string]any{},
		"list_docs":        map[string]any{"space_id": w.alicePrivate},
		"read_doc":         map[string]any{"space_id": w.alicePrivate, "path": "a.md"},
		"write_doc":        map[string]any{"space_id": w.alicePrivate, "path": "a.md", "content": "x"},
		"list_boards":      map[string]any{"space_id": w.alicePrivate},
		"browser_open":     map[string]any{"url": "https://example.com"},
		"browser_tabs":     map[string]any{},
		"browser_snapshot": map[string]any{"tab": "T1"},
	}

	for name, args := range tools {
		code, out := w.call(w.aliceConv, name, args)
		if code != http.StatusForbidden || out["code"] != "conversation_shared_tools" {
			t.Errorf("%s in a shared conversation = %d %v, want 403 conversation_shared_tools", name, code, out)
		}
	}
	if len(rec.calls) != 0 {
		t.Fatalf("the browser was reached for a conversation others post in: %v", rec.calls)
	}
}

func TestToolsComeBackWhenTheLastParticipantLeavesAndStayForReaders(t *testing.T) {
	w := newWorld(t)
	rec := &browserRecorder{}
	w.tools.o.Browser = rec

	w.share(w.aliceConv, w.bob, "viewer")
	w.ok(w.aliceConv, "list_spaces", map[string]any{})
	w.ok(w.aliceConv, "browser_tabs", map[string]any{"browser": "testing"})

	w.exec(`UPDATE conversation_members SET role = 'participant' WHERE conversation_id = ?`, w.aliceConv)
	w.status(http.StatusForbidden, w.aliceConv, "list_spaces", map[string]any{})

	w.exec(`DELETE FROM conversation_members WHERE conversation_id = ?`, w.aliceConv)
	w.status(http.StatusForbidden, w.aliceConv, "list_spaces", map[string]any{})
	// Model the conversation service confirming no shared turns remain.
	w.exec(`UPDATE conversations SET tools_held = 0 WHERE id = ?`, w.aliceConv)
	w.ok(w.aliceConv, "list_spaces", map[string]any{})
	w.ok(w.aliceConv, "browser_tabs", map[string]any{})
	if len(rec.calls) != 2 {
		t.Fatalf("browser calls = %v, want only the testing browser's while readers had the conversation and the personal one after they left", rec.calls)
	}
}

func TestAParticipantsOwnConversationKeepsItsToolsAndNeverReachesTheOwners(t *testing.T) {
	w := newWorld(t)
	w.share(w.aliceConv, w.bob, "participant")

	spaces := w.ok(w.bobConv, "list_spaces", map[string]any{})["spaces"].([]any)
	for _, s := range spaces {
		if id(s.(map[string]any)["id"]) == w.alicePrivate {
			t.Fatalf("the participant's own conversation lists the owner's private space")
		}
	}
	w.status(http.StatusForbidden, w.aliceConv, "read_doc", map[string]any{"space_id": w.alicePrivate, "path": "a.md"})
	w.status(http.StatusForbidden, w.aliceConv, "write_doc", map[string]any{"space_id": w.bobPrivate, "path": "a.md", "content": "x"})
}

func TestConversationSearchStaysPrivateEvenWithOnlyAViewer(t *testing.T) {
	w := newWorld(t)
	w.tools.SetConversations(conversations.New(w.db, nil))
	args := map[string]any{"query": "zanzibar"}
	w.ok(w.aliceConv, "search_conversations", args)
	w.share(w.aliceConv, w.bob, "viewer")
	w.ok(w.aliceConv, "list_spaces", map[string]any{})
	w.status(http.StatusForbidden, w.aliceConv, "search_conversations", args)
	w.status(http.StatusNotFound, w.aliceConv, "list_conversations", map[string]any{})
	w.status(http.StatusNotFound, w.aliceConv, "read_conversation", map[string]any{"conversation_id": w.bobConv})
	w.exec(`UPDATE conversation_members SET role='participant' WHERE conversation_id=?`, w.aliceConv)
	w.status(http.StatusForbidden, w.aliceConv, "search_conversations", args)
	w.status(http.StatusForbidden, w.aliceConv, "list_spaces", map[string]any{})
	w.exec(`DELETE FROM conversation_members WHERE conversation_id=?`, w.aliceConv)
	w.exec(`UPDATE conversations SET tools_held=0 WHERE id=?`, w.aliceConv)
	w.ok(w.aliceConv, "search_conversations", args)
}

type shareDuringSearch struct{ share func() }

func (s shareDuringSearch) Transcript(context.Context, int64) (string, error) {
	s.share()
	return "zanzibar", nil
}

func TestConversationSearchWithholdsResultsWhenAViewerJoins(t *testing.T) {
	w := newWorld(t)
	w.tools.SetConversations(conversations.New(w.db, nil))
	w.tools.o.Search.SetConversations(shareDuringSearch{share: sync.OnceFunc(func() { w.share(w.aliceConv, w.bob, "viewer") })})
	w.status(http.StatusForbidden, w.aliceConv, "search_conversations", map[string]any{"query": "zanzibar"})
}
