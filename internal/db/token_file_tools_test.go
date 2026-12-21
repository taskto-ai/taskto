package db

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestOnlyAPlainTokenKeepsTheFileToolsAndExistingOnesKeepThem(t *testing.T) {
	ctx := t.Context()
	sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := migrate(ctx, sqlDB, upTo(t, 365)); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.com', 'A', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, 1, 'admin')`,
		`INSERT INTO access_tokens (workspace_id, user_id, name, token_hash) VALUES (1, 1, 'plain', 'p')`,
		`INSERT INTO access_tokens (workspace_id, user_id, name, token_hash, read_conversations) VALUES (1, 1, 'reads', 'r', 1)`,
		`INSERT INTO access_tokens (workspace_id, user_id, name, token_hash, audit_read) VALUES (1, 1, 'audit', 'a', 1)`,
		`INSERT INTO access_tokens (workspace_id, user_id, name, token_hash, assistant) VALUES (1, 1, 'assistant', 's', '{"open":"ask"}')`,
	} {
		if _, err := sqlDB.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := migrate(ctx, sqlDB, upTo(t, 366)); err != nil {
		t.Fatal(err)
	}
	fileTools := func(name string) int {
		t.Helper()
		var on int
		if err := sqlDB.QueryRowContext(ctx, `SELECT file_tools FROM access_tokens WHERE name = ?`, name).Scan(&on); err != nil {
			t.Fatal(err)
		}
		return on
	}
	for name, want := range map[string]int{"plain": 1, "reads": 1, "audit": 0, "assistant": 0} {
		if got := fileTools(name); got != want {
			t.Errorf("after the migration %s's file_tools = %d, want %d", name, got, want)
		}
	}

	for _, query := range []string{
		`INSERT INTO access_tokens (workspace_id, user_id, name, token_hash, audit_read, file_tools) VALUES (1, 1, 'new audit', 'na', 1, 1)`,
		`INSERT INTO access_tokens (workspace_id, user_id, name, token_hash, assistant, file_tools) VALUES (1, 1, 'new assistant', 'ns', '{"open":"ask"}', 1)`,
	} {
		if _, err := sqlDB.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"new audit", "new assistant"} {
		if fileTools(name) != 0 {
			t.Errorf("%s holds the file tools", name)
		}
	}
	for _, query := range []string{
		`UPDATE access_tokens SET file_tools = 1 WHERE name = 'audit'`,
		`UPDATE access_tokens SET file_tools = 1 WHERE name = 'assistant'`,
		`UPDATE access_tokens SET assistant = '{"open":"blocked"}' WHERE name = 'plain'`,
	} {
		if _, err := sqlDB.ExecContext(ctx, query); err == nil || !strings.Contains(err.Error(), "plain access token") {
			t.Errorf("%s: %v, want a refusal", query, err)
		}
	}
	for name, want := range map[string]int{"audit": 0, "assistant": 0, "plain": 1} {
		if fileTools(name) != want {
			t.Errorf("a refused update changed %s's file_tools", name)
		}
	}
	if _, err := sqlDB.ExecContext(ctx, `UPDATE access_tokens SET assistant = '{"open":"blocked"}', file_tools = 0 WHERE name = 'plain'`); err != nil || fileTools("plain") != 0 {
		t.Fatalf("making a plain token an assistant's with the file tools off: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `UPDATE access_tokens SET file_tools = 0 WHERE name = 'reads'`); err != nil || fileTools("reads") != 0 {
		t.Fatalf("turning a plain token's file tools off: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `UPDATE access_tokens SET file_tools = 2 WHERE name = 'reads'`); err == nil {
		t.Fatal("file_tools took a value other than 0 or 1")
	}
}
