package agenttools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/knowledge"
)

func (w *world) privateReads(conversation int64) int64 {
	w.t.Helper()
	return w.insert(`SELECT private_reads FROM conversations WHERE id = ?`, conversation)
}

func (w *world) recorded(ws, user int64) int64 {
	w.t.Helper()
	conv := w.conversation(ws, user)
	w.exec(`UPDATE conversations SET private_reads = 0 WHERE id = ?`, conv)
	return conv
}

func (w *world) wantPrivateReads(conversation, want int64, when string) {
	w.t.Helper()
	if got := w.privateReads(conversation); got != want {
		w.t.Fatalf("%s: private_reads = %d, want %d", when, got, want)
	}
}

func (w *world) privateReadsFixture() {
	w.t.Helper()
	w.exec(`UPDATE conversations SET private_reads = 0`)
	for space, text := range map[int64]string{w.alicePrivate: "kumquat salary", w.shared: "papaya roadmap"} {
		w.ok(w.aliceConv, "write_doc", map[string]any{"space_id": space, "path": "note.md", "content": text})
	}
	w.ok(w.aliceConv, "create_card", map[string]any{"space_id": w.alicePrivate, "board_id": w.alicePersonal, "title": "kumquat card"})
	w.record(w.publishedApp(w.alicePrivate, "Mine"), w.alice, "kumquat record")
}

func TestReadingThePrivateSpaceIsRecordedAndNothingElseIs(t *testing.T) {
	w := newWorld(t)
	w.privateReadsFixture()
	w.wantPrivateReads(w.aliceConv, 0, "after writing only")

	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"read_doc", map[string]any{"space_id": w.shared, "path": "note.md"}},
		{"search_docs", map[string]any{"query": "papaya"}},
		{"search_docs", map[string]any{"query": "nothing", "space_id": w.alicePrivate}},
		{"list_spaces", map[string]any{}},
	} {
		conv := w.recorded(w.one, w.alice)
		w.ok(conv, c.tool, c.args)
		w.wantPrivateReads(conv, 0, c.tool)
	}
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"read_doc", map[string]any{"space_id": w.alicePrivate, "path": "note.md"}},
		{"doc_history", map[string]any{"space_id": w.alicePrivate, "path": "note.md"}},
		{"search_docs", map[string]any{"query": "kumquat"}},
		{"search_docs", map[string]any{"query": "kumquat", "space_id": w.alicePrivate}},
		{"search_cards", map[string]any{"query": "kumquat"}},
		{"search_records", map[string]any{"query": "kumquat"}},
		{"list_cards", map[string]any{"space_id": w.alicePrivate, "board_id": w.alicePersonal}},
	} {
		conv := w.recorded(w.one, w.alice)
		w.ok(conv, c.tool, c.args)
		w.wantPrivateReads(conv, 2, c.tool)
	}
	conv := w.recorded(w.one, w.alice)
	w.status(http.StatusNotFound, conv, "read_doc", map[string]any{"space_id": w.alicePrivate, "path": "missing.md"})
	w.status(http.StatusNotFound, conv, "read_doc", map[string]any{"space_id": w.bobPrivate, "path": "note.md"})
	w.wantPrivateReads(conv, 0, "refused reads")
}

func TestAPictureOfThePrivateSpaceIsRecorded(t *testing.T) {
	w := newWorld(t)
	if _, err := w.kb.PutFile(t.Context(), w.space(w.alicePrivate, w.one), "seen.png", bytes.NewReader(w.pngBytes()), "",
		knowledge.Author{Name: "Alice", Email: "alice@example.com"}, ""); err != nil {
		t.Fatal(err)
	}
	conv := w.recorded(w.one, w.alice)
	if _, err := w.tools.CallContent(t.Context(), Caller{Workspace: w.one, User: w.alice, Conversation: conv}, "read_doc",
		json.RawMessage(`{"space_id":`+fmt.Sprint(w.alicePrivate)+`,"path":"seen.png"}`)); err != nil {
		t.Fatal(err)
	}
	w.wantPrivateReads(conv, 2, "a picture")
}

func TestACodingAgentsReadIsRecordedForItsOwnConversation(t *testing.T) {
	w := newWorld(t)
	w.privateReadsFixture()
	args := json.RawMessage(`{"space_id":` + fmt.Sprint(w.alicePrivate) + `,"path":"note.md"}`)
	for name, c := range map[string]Caller{
		"server worker":   {CLITurn: true},
		"paired computer": {OnComputer: true},
	} {
		c.Workspace, c.User, c.Conversation = w.one, w.alice, w.recorded(w.one, w.alice)
		if _, err := w.tools.CallContent(t.Context(), c, "read_doc", args); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		w.wantPrivateReads(c.Conversation, 2, name)
	}
	w.wantPrivateReads(w.bobConv, 0, "another person's conversation")
}

func TestAPrivateReadThatCannotBeRecordedIsNotReleased(t *testing.T) {
	w := newWorld(t)
	w.privateReadsFixture()
	w.exec(`CREATE TRIGGER no_mark BEFORE UPDATE OF private_reads ON conversations BEGIN SELECT RAISE(ABORT, 'no'); END`)
	code, out := w.call(w.aliceConv, "read_doc", map[string]any{"space_id": w.alicePrivate, "path": "note.md"})
	raw, err := json.Marshal(out)
	if code < 500 || strings.Contains(string(raw), "kumquat") || err != nil {
		t.Fatalf("an unrecorded read = %d %s", code, raw)
	}
}

func TestAPrivateReadFollowsItsTextThroughAChildAndASearch(t *testing.T) {
	w := newWorld(t)
	w.childToken()
	job := w.insert(`SELECT id FROM conversation_children`)
	child := w.insert(`SELECT id FROM conversations WHERE origin = 'child:' || ?`, job)
	w.exec(`UPDATE conversations SET private_reads = 0`)
	w.exec(`UPDATE conversation_children SET state = 'done', reply = 'an answer' WHERE id = ?`, job)
	w.ok(w.aliceConv, "read_child_conversation", map[string]any{"id": job})
	w.wantPrivateReads(w.aliceConv, 0, "a child that read nothing")
	w.exec(`UPDATE conversations SET private_reads = 1 WHERE id = ?`, child)
	w.ok(w.aliceConv, "read_child_conversation", map[string]any{"id": job})
	w.wantPrivateReads(w.aliceConv, 1, "a child that may have read")

	src := &fakeTranscripts{text: map[int64]string{}}
	w.tools.SetConversations(conversations.New(w.db, nil))
	w.tools.o.Search.SetConversations(src)
	found, finder := w.recorded(w.one, w.alice), w.recorded(w.one, w.alice)
	src.text[w.insert(`SELECT agent_id FROM conversations WHERE id = ?`, found)] = "zanzibar figures\n"
	w.exec(`UPDATE conversations SET private_reads = 2, updated_at = '2030-01-01T00:00:00.000Z' WHERE id = ?`, found)
	if out := w.ok(finder, "search_conversations", map[string]any{"query": "zanzibar"}); len(hits(out, "conversation_id")) != 1 {
		t.Fatalf("the search found %v", out)
	}
	w.wantPrivateReads(finder, 2, "a search that found it")
}

func TestEveryToolSaidToReturnNothingReadExists(t *testing.T) {
	w := newWorld(t)
	for name := range returnsNothingRead {
		if w.tools.tools[name] == nil {
			t.Errorf("no such tool: %s", name)
		}
	}
}
