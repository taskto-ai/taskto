package agenttools

import (
	"context"
	"encoding/json"
	"testing"

	"taskto.ai/taskto/internal/boards"
)

type sharedSeed struct {
	board, card, app int64
}

func (w *world) seedShared() sharedSeed {
	w.t.Helper()
	ctx := context.Background()
	w.ok(w.aliceConv, "write_doc", map[string]any{"space_id": w.shared, "path": "notes.md", "content": "# Notes\n\nzanzibar document"})
	actor := boards.Actor{UserID: w.alice}
	board, err := w.tools.o.Boards.CreateBoard(ctx, actor, w.shared, "Roadmap")
	if err != nil {
		w.t.Fatal(err)
	}
	card, err := w.tools.o.Boards.CreateCard(ctx, actor, w.shared, board.ID, boards.NewCard{Title: "Ship it", Body: "zanzibar card"})
	if err != nil {
		w.t.Fatal(err)
	}
	app := w.publishedApp(w.shared, "Tracker")
	w.record(app, w.alice, "zanzibar record")
	return sharedSeed{board: board.ID, card: card.ID, app: app}
}

type namedCall struct {
	tool string
	args map[string]any
}

func (w *world) sharedReads(seed sharedSeed) []namedCall {
	space := w.shared
	return []namedCall{
		{"list_docs", map[string]any{"space_id": space}},
		{"read_doc", map[string]any{"space_id": space, "path": "notes.md"}},
		{"doc_history", map[string]any{"space_id": space, "path": "notes.md"}},
		{"search_docs", map[string]any{"query": "zanzibar", "space_id": space}},
		{"list_boards", map[string]any{"space_id": space}},
		{"list_cards", map[string]any{"space_id": space, "board_id": seed.board}},
		{"show_card", map[string]any{"space_id": space, "board_id": seed.board, "card_id": seed.card}},
		{"search_cards", map[string]any{"query": "zanzibar", "space_id": space}},
		{"list_apps", map[string]any{"space_id": space}},
		{"show_app", map[string]any{"space_id": space, "app_id": seed.app}},
		{"list_app_rows", map[string]any{"space_id": space, "app_id": seed.app}},
		{"query_app_rows", map[string]any{"space_id": space, "app_id": seed.app}},
		{"search_records", map[string]any{"query": "zanzibar", "space_id": space}},
		{"list_members", map[string]any{"space_id": space}},
	}
}

func (w *world) sharedWrites(seed sharedSeed) []namedCall {
	space := w.shared
	return []namedCall{
		{"write_doc", map[string]any{"space_id": space, "path": "more.md", "content": "more"}},
		{"create_card", map[string]any{"space_id": space, "board_id": seed.board, "title": "Another"}},
		{"comment_card", map[string]any{"space_id": space, "board_id": seed.board, "card_id": seed.card, "body": "hello"}},
		{"create_board", map[string]any{"space_id": space, "name": "Second"}},
	}
}

func (w *world) setOffline(space int64, on bool) {
	w.t.Helper()
	v := 0
	if on {
		v = 1
	}
	w.exec(`UPDATE spaces SET offline_downloads = ? WHERE id = ?`, v, space)
}

func (w *world) callAs(c Caller, tool string, args map[string]any) (json.RawMessage, error) {
	w.t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		w.t.Fatal(err)
	}
	return w.tools.Call(context.Background(), c, tool, raw)
}

func (w *world) caller(user, conv int64) Caller {
	return Caller{Workspace: w.one, User: user, Conversation: conv}
}

func requireNoError(t *testing.T, label string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", label, err)
	}
}
