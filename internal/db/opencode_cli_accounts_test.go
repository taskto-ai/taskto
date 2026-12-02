package db

import (
	"path/filepath"
	"testing"
)

func TestOpenCodeAccountMigrationPreservesSessionsAndSwitchQueue(t *testing.T) {
	ctx := t.Context()
	sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := migrate(ctx, sqlDB, migrationsBefore(t, "_opencode_cli_accounts.sql")); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := sqlDB.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for _, q := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.test', 'A', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'W')`,
		`INSERT INTO conversations (id, workspace_id, owner_id, agent_id) VALUES (5, 1, 1, 9)`,
		`INSERT INTO cli_shared_accounts (id, workspace_id, cli, label, base_url) VALUES (9, 1, 'claude', 'team', 'https://gateway.example.test')`,
		`INSERT INTO cli_accounts (id, user_id, cli, slot, label, state, auth_method, limits) VALUES (7, 1, 'codex', 2, 'Work', 'reconnect', 'chatgpt', '[]')`,
		`INSERT INTO cli_accounts (id, user_id, cli, shared_account_id, state) VALUES (8, 1, 'claude', 9, 'connected')`,
		`INSERT INTO cli_sessions (conversation_id, account_id, session_id, used, skills_hash) VALUES (5, 7, 'old-session', 6, 'skills-stamp'), (5, 8, 'shared-session', 7, '')`,
		`INSERT INTO cli_switch_queue (user_id, position, account_id) VALUES (1, 1, 7)`,
		`INSERT INTO cli_switch_queue (user_id, position, shared_account_id) VALUES (1, 2, 9)`,
		`INSERT INTO cli_switch_queue (user_id, position, provider, model_id) VALUES (1, 3, 'test-provider', 'test-model')`,
	} {
		exec(q)
	}
	if _, err := Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	check := func(q, want string) {
		t.Helper()
		var got string
		if err := sqlDB.QueryRowContext(ctx, q).Scan(&got); err != nil || got != want {
			t.Fatalf("%s = %q, %v; want %q", q, got, err, want)
		}
	}
	check(`SELECT cli || ':' || slot || ':' || label || ':' || state || ':' || auth_method || ':' || limits FROM cli_accounts WHERE id = 7`, "codex:2:Work:reconnect:chatgpt:[]")
	check(`SELECT shared_account_id FROM cli_accounts WHERE id = 8`, "9")
	check(`SELECT session_id || ':' || used || ':' || skills_hash FROM cli_sessions WHERE conversation_id = 5 AND account_id = 7`, "old-session:6:skills-stamp")
	check(`SELECT session_id || ':' || used || ':' || skills_hash FROM cli_sessions WHERE conversation_id = 5 AND account_id = 8`, "shared-session:7:")
	check(`SELECT account_id FROM cli_switch_queue WHERE user_id = 1 AND position = 1`, "7")
	check(`SELECT shared_account_id FROM cli_switch_queue WHERE user_id = 1 AND position = 2`, "9")
	check(`SELECT provider || ':' || model_id FROM cli_switch_queue WHERE user_id = 1 AND position = 3`, "test-provider:test-model")
	exec(`INSERT INTO cli_accounts (id, user_id, cli, slot, state) VALUES (10, 1, 'opencode', 1, 'connected'), (11, 1, 'opencode', 2, 'connected')`)
	for _, q := range []string{
		`INSERT INTO cli_accounts (user_id, cli, slot, state) VALUES (1, 'opencode', 1, 'connected')`,
		`INSERT INTO cli_accounts (user_id, cli, state) VALUES (1, 'opencode', 'connected')`,
		`INSERT INTO cli_accounts (user_id, cli, slot, shared_account_id, state) VALUES (1, 'opencode', 3, 9, 'connected')`,
		`INSERT INTO cli_accounts (user_id, cli, shared_account_id, state) VALUES (1, 'claude', 9, 'connected')`,
		`INSERT INTO cli_shared_accounts (workspace_id, cli, label, base_url) VALUES (1, 'opencode', 'team', 'https://gateway.example.test')`,
	} {
		if _, err := sqlDB.ExecContext(ctx, q); err == nil {
			t.Errorf("unexpectedly accepted %s", q)
		}
	}
	exec(`DELETE FROM cli_accounts WHERE id = 7`)
	check(`SELECT count(*) FROM cli_sessions WHERE account_id = 7`, "0")
	check(`SELECT count(*) FROM cli_switch_queue WHERE account_id = 7`, "0")
	check(`SELECT count(*) FROM pragma_foreign_key_check`, "0")
}
