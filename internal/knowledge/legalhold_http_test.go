package knowledge

import (
	"context"
	"encoding/base64"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/legalholds"
	"taskto.ai/taskto/internal/retention"
)

func TestHTTPLegalHoldRefusesHistoryRemovalAndFolderDeletionWithUnversionedFiles(t *testing.T) {
	w := newWorld(t, Options{})
	holds := legalholds.New(w.e.db, legalholds.Sweeps{Audit: retention.Fixed(0), Apps: retention.Fixed(0)})
	w.e.store.SetLegalHold(func(sp access.Space) (bool, error) {
		return holds.SpaceInForce(context.Background(), sp.ID, sp.Generation)
	})
	put := func(path, content, base string) Entry {
		t.Helper()
		body := map[string]string{"content": content}
		if !IsMarkdown(path) {
			body = map[string]string{"content_base64": base64.StdEncoding.EncodeToString([]byte(content))}
		}
		status := http.StatusCreated
		if base != "" {
			body["base_version"], status = base, http.StatusOK
		}
		rec := w.alice.do(http.MethodPut, spacePath(w.team, "/docs/"+path), body)
		expect(t, rec, status)
		return *decode[Result](t, rec).Doc
	}
	v := put("notes.md", "private", "")
	v = put("notes.md", "public", v.Version)
	put("folder/a.md", "alpha", "")
	song := put("folder/song.mp3", "the song", "")

	var holdID int64
	if err := w.e.db.QueryRow(`INSERT INTO legal_holds (workspace_id, kind, space_id, space_generation, placed_by)
		SELECT workspace_id, 'space', id, generation, ? FROM spaces WHERE id = ? RETURNING id`, w.owner.id, w.team.ID).Scan(&holdID); err != nil {
		t.Fatal(err)
	}
	audited := func() int {
		var n int
		if err := w.e.db.QueryRow(`SELECT count(*) FROM audit_events`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	events := audited()
	commits := func() int {
		return len(decode[History](t, w.alice.do(http.MethodGet, spacePath(w.team, "/history"), nil)).Commits)
	}
	before := commits()

	history := spacePath(w.team, "/history/notes.md")
	expectCode(t, w.owner.do(http.MethodDelete, history, map[string]string{"base_version": v.Version}), http.StatusConflict, "legal_hold_in_force", map[string]any{"path": "notes.md"})

	preview := decode[FolderDeletionPreview](t, w.alice.do(http.MethodGet, spacePath(w.team, "/folder-deletion/folder"), nil))
	expectCode(t, w.alice.do(http.MethodPost, spacePath(w.team, "/folder-deletion/folder"), map[string]string{"version": preview.Version}),
		http.StatusConflict, "legal_hold_in_force", map[string]any{"path": "folder"})
	expectCode(t, w.alice.do(http.MethodDelete, spacePath(w.team, "/docs/folder/song.mp3"), map[string]string{"base_version": song.Version}),
		http.StatusConflict, "legal_hold_in_force", map[string]any{"path": "folder/song.mp3"})

	if got := commits(); got != before {
		t.Fatalf("refused requests made commits: %d, want %d", got, before)
	}
	if got := audited(); got != events {
		t.Fatalf("refused requests recorded %d audit rows", got-events)
	}
	if h := decode[History](t, w.alice.do(http.MethodGet, history, nil)).Commits; len(h) != 2 || !*h[1].Versioned {
		t.Fatalf("history of notes.md = %+v", h)
	}
	rec := w.alice.do(http.MethodGet, spacePath(w.team, "/docs/folder/song.mp3?raw=true"), nil)
	expect(t, rec, http.StatusOK)

	if _, err := w.e.db.Exec(`UPDATE legal_holds SET released_at = '2026-12-21T00:00:00.000Z', released_by = ? WHERE id = ?`, w.owner.id, holdID); err != nil {
		t.Fatal(err)
	}
	expect(t, w.owner.do(http.MethodDelete, history, map[string]string{"base_version": v.Version}), http.StatusOK)
	preview = decode[FolderDeletionPreview](t, w.alice.do(http.MethodGet, spacePath(w.team, "/folder-deletion/folder"), nil))
	expect(t, w.alice.do(http.MethodPost, spacePath(w.team, "/folder-deletion/folder"), map[string]string{"version": preview.Version}), http.StatusOK)
}
