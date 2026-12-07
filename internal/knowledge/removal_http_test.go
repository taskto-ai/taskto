package knowledge

import (
	"encoding/hex"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/audit"
)

func noisyText(n int) string {
	noise := rand.NewChaCha8([32]byte{7})
	b := make([]byte, n/2)
	_, _ = noise.Read(b)
	return hex.EncodeToString(b)
}

func (w *world) putVersions(path string, n int) Entry {
	w.e.t.Helper()
	var cur Entry
	for i := range n {
		body := map[string]string{"content": fmt.Sprintf("%d %s", i, noisyText(4<<10))}
		status := http.StatusCreated
		if i > 0 {
			body["base_version"], status = cur.Version, http.StatusOK
		}
		rec := w.alice.do(http.MethodPut, spacePath(w.team, "/docs/"+path), body)
		expect(w.e.t, rec, status)
		cur = *decode[Result](w.e.t, rec).Doc
	}
	return cur
}

func (w *world) removalEvents() []audit.Row {
	w.e.t.Helper()
	rows, err := audit.List(ctx, w.e.db, audit.Filter{Workspace: w.ws, Action: audit.DocumentVersionsRemoved})
	if err != nil {
		w.e.t.Fatal(err)
	}
	return rows
}

func (w *world) refusedRemovalTargets(target string) []struct {
	name   string
	u      *user
	target string
	status int
	code   string
} {
	other := w.otherWorkspace()
	return []struct {
		name   string
		u      *user
		target string
		status int
		code   string
	}{
		{"an editor who isn't an admin", w.alice, target, http.StatusForbidden, "admin_only"},
		{"a viewer", w.bob, target, http.StatusForbidden, "space_read_only"},
		{"a member of no shared space", w.mallory, target, http.StatusNotFound, "space_not_found"},
		{"another workspace's admin", w.stranger, target, http.StatusNotFound, "workspace_not_found"},
		{"another workspace's admin, through it", w.stranger,
			fmt.Sprintf("/api/workspaces/%d/spaces/%d%s", other, w.team.ID, strings.TrimPrefix(target, spacePath(w.team, ""))), http.StatusNotFound, "space_not_found"},
		{"no session", &user{e: w.e}, target, http.StatusUnauthorized, "not_logged_in"},
	}
}

func (w *world) token() string {
	w.e.t.Helper()
	rec := w.owner.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/tokens", w.ws), map[string]string{"name": "script"})
	expect(w.e.t, rec, http.StatusCreated)
	return decode[struct{ Token string }](w.e.t, rec).Token
}

func (w *world) otherWorkspace() int64 {
	w.e.t.Helper()
	res, err := w.e.db.Exec(`INSERT INTO workspaces (name) VALUES ('Elsewhere')`)
	if err != nil {
		w.e.t.Fatal(err)
	}
	other, _ := res.LastInsertId()
	if _, err := w.e.db.Exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, other, w.stranger.id); err != nil {
		w.e.t.Fatal(err)
	}
	return other
}

func TestHTTPRemovingOldVersionsIsAudited(t *testing.T) {
	w := newWorld(t, Options{})
	cur := w.putVersions("notes.md", 3)
	target := spacePath(w.team, "/history/notes.md")

	for _, tt := range w.refusedRemovalTargets(target) {
		t.Run(tt.name, func(t *testing.T) {
			expectCode(t, tt.u.do(http.MethodDelete, tt.target, nil), tt.status, tt.code, nil)
		})
	}
	expectCode(t, w.owner.do(http.MethodDelete, target, map[string]string{"base_version": "0000000000000000000000000000000000000000"}), http.StatusConflict, "doc_changed", map[string]any{"path": "notes.md"})
	expectCode(t, w.owner.do(http.MethodDelete, spacePath(w.team, "/history/never.md"), nil), http.StatusNotFound, "doc_not_found", nil)
	if n := len(w.removalEvents()); n != 0 {
		t.Fatalf("%d audit rows after requests that were refused", n)
	}

	rec := w.owner.do(http.MethodDelete, target, map[string]string{"base_version": cur.Version})
	expect(t, rec, http.StatusOK)
	got := decode[Removed](t, rec)
	if got.Removed != 2 || got.SizeAfter >= got.SizeBefore {
		t.Fatalf("removed = %s", rec.Body)
	}
	rows := w.removalEvents()
	if len(rows) != 1 {
		t.Fatalf("audit rows = %+v", rows)
	}
	row := rows[0]
	if *row.ActorID != w.owner.id || *row.WorkspaceID != w.ws || row.TargetType != audit.TargetSpace || *row.TargetID != w.team.ID {
		t.Fatalf("row = %+v", row)
	}
	if row.Details["versions"] != float64(2) || row.Details["freed_bytes"] != float64(got.SizeBefore-got.SizeAfter) {
		t.Fatalf("details = %+v", row.Details)
	}
	if strings.Contains(fmt.Sprint(row.Details), "notes") {
		t.Fatalf("the path is in the audit row: %+v", row.Details)
	}

	expect(t, w.owner.do(http.MethodDelete, target, nil), http.StatusOK)
	if n := len(w.removalEvents()); n != 1 {
		t.Fatalf("%d audit rows after a removal that had nothing to remove", n)
	}
}

func TestHTTPPreviewOfRemovingOldVersions(t *testing.T) {
	w := newWorld(t, Options{})
	cur := w.putVersions("notes.md", 3)
	target := spacePath(w.team, "/history-removal/notes.md")

	for _, tt := range w.refusedRemovalTargets(target) {
		t.Run(tt.name, func(t *testing.T) {
			expectCode(t, tt.u.do(http.MethodGet, tt.target, nil), tt.status, tt.code, nil)
		})
	}
	r := httptest.NewRequest(http.MethodGet, target, nil)
	r.Header.Set("Authorization", "Bearer "+w.token())
	rec := httptest.NewRecorder()
	w.e.h.ServeHTTP(rec, r)
	if rec.Code < 400 {
		t.Fatalf("an access token read the preview: %d", rec.Code)
	}

	before := decode[History](t, w.owner.do(http.MethodGet, spacePath(w.team, "/history/notes.md"), nil)).Commits
	rec = w.owner.do(http.MethodGet, target, nil)
	expect(t, rec, http.StatusOK)
	got := decode[RemovalPreview](t, rec)
	if got.Version != cur.Version || got.Versions != 2 || got.Bytes < 2*4<<10 || got.Size <= 0 {
		t.Fatalf("preview = %s", rec.Body)
	}
	after := decode[History](t, w.owner.do(http.MethodGet, spacePath(w.team, "/history/notes.md"), nil)).Commits
	if !reflect.DeepEqual(before, after) || len(w.removalEvents()) != 0 {
		t.Fatal("a preview changed the space")
	}

	removed := decode[Removed](t, w.owner.do(http.MethodDelete, spacePath(w.team, "/history/notes.md"), nil))
	if removed.SizeBefore != got.Size {
		t.Fatalf("the preview's size %d is not the removal's %d", got.Size, removed.SizeBefore)
	}
	if freed := removed.SizeBefore - removed.SizeAfter; freed <= 0 || freed > got.Bytes {
		t.Fatalf("freed %d, the preview's bound was %d", freed, got.Bytes)
	}
	again := decode[RemovalPreview](t, w.owner.do(http.MethodGet, target, nil))
	if again.Versions != 0 || again.Bytes != 0 {
		t.Fatalf("preview after the removal = %+v", again)
	}

	expectCode(t, w.owner.do(http.MethodGet, spacePath(w.team, "/history-removal/never.md"), nil), http.StatusNotFound, "doc_not_found", nil)
	expect(t, w.alice.do(http.MethodPut, spacePath(w.team, "/docs/dir/a.md"), map[string]string{"content": "x"}), http.StatusCreated)
	expect(t, w.owner.do(http.MethodGet, spacePath(w.team, "/history-removal/dir"), nil), http.StatusBadRequest)
	expect(t, w.alice.do(http.MethodDelete, spacePath(w.team, "/docs/notes.md"), nil), http.StatusOK)
	gone := decode[RemovalPreview](t, w.owner.do(http.MethodGet, target, nil))
	if gone.Version != "" || gone.Versions == 0 {
		t.Fatalf("preview of a deleted file = %+v", gone)
	}
}

func TestHTTPASpaceOverALoweredCapGetsBackUnderIt(t *testing.T) {
	w := newWorld(t, Options{})
	w.putVersions("notes.md", 6)
	preview := decode[RemovalPreview](t, w.owner.do(http.MethodGet, spacePath(w.team, "/history-removal/notes.md"), nil))
	cap := preview.Size - 1
	w.e.store.SetLimits(Options{MaxRepoSize: cap})

	full := w.alice.do(http.MethodPut, spacePath(w.team, "/docs/next.md"), map[string]string{"content": "room?"})
	if full.Code != http.StatusInsufficientStorage {
		t.Fatalf("a write to a space over its cap = %d: %s", full.Code, full.Body)
	}

	rec := w.owner.do(http.MethodDelete, spacePath(w.team, "/history/notes.md"), nil)
	expect(t, rec, http.StatusOK)
	removed := decode[Removed](t, rec)
	if removed.SizeAfter >= cap-changeOverhead {
		t.Fatalf("size after = %d, cap = %d", removed.SizeAfter, cap)
	}
	expect(t, w.alice.do(http.MethodPut, spacePath(w.team, "/docs/next.md"), map[string]string{"content": "room again"}), http.StatusCreated)
}
