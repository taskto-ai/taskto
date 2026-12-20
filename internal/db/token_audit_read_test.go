package db

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestAnAuditReadTokenHoldsNoOtherScopeAndOnlyAnAdminHasOne(t *testing.T) {
	ctx := t.Context()
	sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := migrate(ctx, sqlDB, upTo(t, 330)); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.com', 'A', 'x'), (2, 'b@example.com', 'B', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, 1, 'admin'), (1, 2, 'member')`,
		`INSERT INTO access_tokens (workspace_id, user_id, name, token_hash) VALUES (1, 1, 'old', 'old')`,
	} {
		if _, err := sqlDB.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	upgraded := upTo(t, 330)
	const name = "0341_token_audit_read.sql"
	upgraded[name] = upTo(t, 341)[name]
	if _, err := migrate(ctx, sqlDB, upgraded); err != nil {
		t.Fatal(err)
	}
	var old int
	if err := sqlDB.QueryRowContext(ctx, `SELECT audit_read FROM access_tokens WHERE name = 'old'`).Scan(&old); err != nil || old != 0 {
		t.Fatalf("an existing token's audit_read = %d, %v", old, err)
	}

	insert := `INSERT INTO access_tokens (workspace_id, user_id, name, token_hash, audit_read, read_conversations, assistant) VALUES (1, ?, ?, ?, 1, ?, ?)`
	if _, err := sqlDB.ExecContext(ctx, insert, 1, "alone", "a", 0, nil); err != nil {
		t.Fatalf("an admin's audit:read token: %v", err)
	}
	for name, args := range map[string][]any{
		"by a member":             {2, "m", "b", 0, nil},
		"with conversation read":  {1, "c", "c", 1, nil},
		"with an assistant grant": {1, "d", "d", 0, `{"open":"ask"}`},
	} {
		if _, err := sqlDB.ExecContext(ctx, insert, args...); err == nil || !strings.Contains(err.Error(), "audit:read") {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := sqlDB.ExecContext(ctx, `UPDATE access_tokens SET read_conversations = 1 WHERE name = 'alone'`); err == nil {
		t.Fatal("an audit:read token took a second scope")
	}
}
