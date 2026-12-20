package agenttools

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/legalholds"
	"taskto.ai/taskto/internal/retention"
)

func TestAnAgentCannotDeleteAnUnversionedFileInAHeldSpace(t *testing.T) {
	w := newWorld(t)
	holds := legalholds.New(w.db, legalholds.Sweeps{Audit: retention.Fixed(0), Apps: retention.Fixed(0)})
	w.kb.SetLegalHold(func(sp access.Space) (bool, error) {
		return holds.SpaceInForce(context.Background(), sp.ID, sp.Generation)
	})
	by := knowledge.Author{Name: "Alice", Email: "alice@example.com"}
	put, err := w.kb.PutFile(context.Background(), access.Space{ID: w.shared, WorkspaceID: w.one, Access: access.Write}, "clip.mp4", strings.NewReader("the recording"), "", by, "")
	if err != nil {
		t.Fatal(err)
	}
	version := put.Doc.Version
	var hold int64
	if err := w.db.QueryRow(`INSERT INTO legal_holds (workspace_id, kind, space_id, space_generation, placed_by)
		SELECT workspace_id, 'space', id, generation, ? FROM spaces WHERE id = ? RETURNING id`, w.alice, w.shared).Scan(&hold); err != nil {
		t.Fatal(err)
	}

	code, out := w.call(w.aliceConv, "delete_doc", map[string]any{"space_id": w.shared, "path": "clip.mp4", "base_version": version})
	msg, _ := out["error"].(string)
	if code != http.StatusConflict || !strings.Contains(msg, "legal hold") {
		t.Fatalf("delete_doc in a held space = %d %v, want 409 naming the legal hold", code, out)
	}
	if _, err := w.kb.Read(context.Background(), access.Space{ID: w.shared, WorkspaceID: w.one, Access: access.Read}, "clip.mp4", ""); err != nil {
		t.Fatalf("the file after the refusals: %v", err)
	}

	w.exec(`UPDATE legal_holds SET released_at = '2026-12-21T00:00:00.000Z', released_by = ? WHERE id = ?`, w.alice, hold)
	code, out = w.call(w.aliceConv, "delete_doc", map[string]any{"space_id": w.shared, "path": "clip.mp4", "base_version": version})
	if code != http.StatusBadRequest || !strings.Contains(out["error"].(string), "unversioned") {
		t.Fatalf("after the release the agent's own rule applies: %d %v", code, out)
	}
}
