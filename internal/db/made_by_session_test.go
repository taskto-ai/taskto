package db

import (
	"path/filepath"
	"testing"
)

func TestOlderSessionsAndTokensHaveNoMakerAndNewOnesPassItOn(t *testing.T) {
	ctx := t.Context()
	sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := migrate(ctx, sqlDB, upTo(t, 405)); err != nil {
		t.Fatal(err)
	}
	exec := func(query string) {
		t.Helper()
		if _, err := sqlDB.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.com', 'A', 'x')`)
	exec(`INSERT INTO workspaces (id, name) VALUES (1, 'One')`)
	exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, 1, 'admin')`)
	exec(`INSERT INTO sessions (public_id, token_hash, user_id, expires_at) VALUES ('old', 'old', 1, '2099-01-01T00:00:00.000Z')`)
	exec(`INSERT INTO access_tokens (workspace_id, user_id, name, token_hash) VALUES (1, 1, 'old', 'old')`)
	if _, err := migrate(ctx, sqlDB, upTo(t, 406)); err != nil {
		t.Fatal(err)
	}
	makers := func() (list string) {
		t.Helper()
		if err := sqlDB.QueryRowContext(ctx, `SELECT coalesce(group_concat(name || '<' || coalesce(made_by, ''), ' '), '') FROM (
			SELECT token_hash AS name, made_by FROM sessions UNION ALL SELECT token_hash, made_by FROM access_tokens ORDER BY 1)`).Scan(&list); err != nil {
			t.Fatal(err)
		}
		return list
	}
	if got := makers(); got != "old< old<" {
		t.Fatalf("after the upgrade: %s", got)
	}
	exec(`INSERT INTO sessions (public_id, token_hash, user_id, expires_at, made_by) VALUES
		('b', 'b', 1, '2099-01-01T00:00:00.000Z', 'old'), ('c', 'c', 1, '2099-01-01T00:00:00.000Z', 'b')`)
	exec(`INSERT INTO access_tokens (workspace_id, user_id, name, token_hash, made_by) VALUES (1, 1, 't', 't', 'b')`)
	exec(`DELETE FROM sessions WHERE public_id = 'b'`)
	if got := makers(); got != "c<old old< old< t<old" {
		t.Fatalf("after the middle one ended: %s", got)
	}
	exec(`DELETE FROM sessions WHERE public_id IN ('old', 'c')`)
	if got := makers(); got != "old< t<" {
		t.Fatalf("after all of them ended: %s", got)
	}
}
