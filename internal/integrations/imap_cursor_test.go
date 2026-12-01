package integrations

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
)

func TestIMAPCursorLifecycle(t *testing.T) {
	e := newEnv(t, "")
	owner, ws := e.setup()
	settings := map[string]string{"host": "mail.example.com", "port": "993", "username": "user@example.com"}
	in := e.create(owner, ws, map[string]any{"provider": "email_imap", "name": "mail", "settings": settings, "secrets": map[string]string{"password": "first-password"}})
	ctx := context.Background()
	snapshot := func() imapSnapshot {
		t.Helper()
		s, err := e.store.imapSnapshot(ctx, ws, in.ID)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	save := func(s imapSnapshot, c imapCursor) error {
		return e.store.saveIMAPCursor(ctx, ws, in.ID, s.Revision, s.Cursor, c)
	}
	initial := snapshot()
	if initial.Cursor != nil {
		t.Fatal("first observation must have no cursor")
	}
	c := imapCursor{UIDValidity: 4, NextUID: 100}
	if err := save(initial, c); err != nil {
		t.Fatal(err)
	}
	if err := save(initial, c); !errors.Is(err, errCursorStale) {
		t.Fatalf("competing initialization: %v", err)
	}
	first := snapshot()
	if first.Cursor == nil || first.Cursor.NextUID != 100 {
		t.Fatalf("initial cursor: %+v", first.Cursor)
	}
	c.NextUID = 101
	if err := save(first, c); err != nil {
		t.Fatal(err)
	}
	if err := save(first, c); !errors.Is(err, errCursorStale) {
		t.Fatalf("competing update: %v", err)
	}
	current := snapshot()
	c.UIDValidity, c.NextUID, c.RescanSince = 5, 1, "2026-11-30"
	if err := save(current, c); err != nil {
		t.Fatal(err)
	}
	if got := snapshot().Cursor; got.RescanSince != c.RescanSince || got.UIDValidity != 5 {
		t.Fatalf("rescan: %+v", got)
	}
	stale := snapshot()
	path := wsPath(ws, fmt.Sprintf("integrations/%d", in.ID))
	settings["folder"] = "Support"
	expect(t, owner.do(http.MethodPatch, path, map[string]any{"settings": settings}), http.StatusOK)
	if err := save(stale, c); !errors.Is(err, errCursorStale) {
		t.Fatalf("settings change: %v", err)
	}
	after := snapshot()
	if after.Cursor != nil {
		t.Fatal("settings change retained cursor")
	}
	if err := save(after, imapCursor{UIDValidity: 8, NextUID: 25}); err != nil {
		t.Fatal(err)
	}
	stale = snapshot()
	expect(t, owner.do(http.MethodPatch, path, map[string]any{"secrets": map[string]string{"password": "second-password"}}), http.StatusOK)
	if err := save(stale, c); !errors.Is(err, errCursorStale) {
		t.Fatalf("password change: %v", err)
	}
	after = snapshot()
	if after.Cursor == nil || *after.Cursor != *stale.Cursor {
		t.Fatal("password change reset cursor")
	}
	expect(t, owner.do(http.MethodPatch, path, map[string]any{"disabled": true}), http.StatusOK)
	if _, err := e.store.imapSnapshot(ctx, ws, in.ID); !errors.Is(err, errCursorStale) {
		t.Fatalf("disabled integration: %v", err)
	}
	expect(t, owner.do(http.MethodPatch, path, map[string]any{"disabled": false}), http.StatusOK)
	if err := save(after, c); !errors.Is(err, errCursorStale) {
		t.Fatalf("disable and re-enable: %v", err)
	}
	enabled := snapshot()
	if enabled.Cursor == nil || *enabled.Cursor != *after.Cursor {
		t.Fatal("disable and re-enable reset cursor")
	}
	if err := save(enabled, c); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`DELETE FROM integrations WHERE id = ?`, in.ID); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := e.db.QueryRow(`SELECT count(*) FROM integration_cursors WHERE integration_id = ?`, in.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("cleanup: count %d, %v", count, err)
	}
	if err := save(enabled, c); !errors.Is(err, errCursorStale) {
		t.Fatalf("removed integration: %v", err)
	}
}
