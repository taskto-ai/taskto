package agenttools

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/knowledge"
)

type fileEntries struct {
	conversations.Runtime
	id  int64
	raw json.RawMessage
}

func (r fileEntries) Entries(_ context.Context, id, _ int64, _ int) (json.RawMessage, error) {
	if id != r.id {
		return json.RawMessage(`{"entries":[]}`), nil
	}
	return r.raw, nil
}

func TestOnlyTheAttachingConversationCanReadTheSelectedVersion(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	path := "attachments/.personal/plan.md"
	entry := w.seed(w.alicePrivate, w.one, path, []byte("attached draft"))
	w.seed(w.alicePrivate, w.one, "attachments/wiki/asset.md", []byte("wiki asset"))
	args := map[string]any{"space_id": w.alicePrivate, "path": path}
	if docs := w.ok(w.aliceConv, "list_docs", map[string]any{"space_id": w.alicePrivate})["docs"].([]any); len(docs) != 1 {
		t.Fatalf("wiki browse = %v", docs)
	}
	w.status(http.StatusNotFound, w.aliceConv, "read_doc", args)
	w.status(http.StatusNotFound, w.aliceConv, "move_doc", map[string]any{"space_id": w.alicePrivate, "from": "attachments", "to": "old"})
	w.status(http.StatusNotFound, w.aliceConv, "write_doc", map[string]any{"space_id": w.alicePrivate, "path": path, "content": "changed"})

	rt := fileEntries{id: w.insert(`SELECT agent_id FROM conversations WHERE id = ?`, w.aliceConv)}
	var err error
	rt.raw, err = json.Marshal(map[string]any{"entries": []any{map[string]any{
		"id": 1, "kind": "taskto.input",
		"data": map[string]any{"author": w.alice, "files": []conversations.FileRef{{Space: w.alicePrivate, Path: path, Version: entry.Doc.Version}}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	svc := conversations.New(w.db, func(context.Context) (conversations.Runtime, error) { return rt, nil })
	t.Cleanup(func() { _ = svc.Close(ctx) })
	w.tools.SetConversations(svc)

	other := w.conversation(w.one, w.alice)
	w.status(http.StatusNotFound, other, "read_doc", args)
	w.status(http.StatusNotFound, w.aliceConv2, "read_doc", args)
	w.status(http.StatusNotFound, w.bobConv, "read_doc", args)
	if out := w.ok(w.aliceConv, "read_doc", args); out["content"] != "attached draft" {
		t.Fatalf("attached file = %v", out)
	}
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.tools.Call(ctx, Caller{Workspace: w.one, User: w.alice, Token: "other-client"}, "read_doc", raw); err == nil {
		t.Fatal("a workspace token read the attachment")
	}
	w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, w.aliceConv, w.bob)
	w.status(http.StatusNotFound, w.aliceConv, "read_doc", args)
	w.exec(`DELETE FROM conversation_members WHERE conversation_id = ?`, w.aliceConv)
	w.markPrivate(w.alicePrivate, path, false)
	w.status(http.StatusNotFound, w.aliceConv, "read_doc", args)
	w.exec(`DELETE FROM agent_private_paths WHERE space_id = ? AND path = ?`, w.alicePrivate, path)
	sp := w.space(w.alicePrivate, w.one)
	if _, err := w.kb.Put(ctx, sp, path, []byte("replacement"), entry.Doc.Version,
		knowledge.Author{Name: "Alice", Email: "alice@example.com"}, ""); err != nil {
		t.Fatal(err)
	}
	w.status(http.StatusNotFound, w.aliceConv, "read_doc", args)
}
