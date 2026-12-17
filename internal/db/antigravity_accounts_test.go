package db

import (
	"path/filepath"
	"testing"
)

func TestAntigravityAccountsKeepWhatTheRebuildWouldCascade(t *testing.T) {
	ctx := t.Context()
	sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
	MigrateUpTo(t, sqlDB, 296)
	f := &nodeFixture{t: t, ctx: ctx, db: sqlDB}
	for _, q := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.test', 'A', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, 1, 'admin')`,
		`INSERT INTO conversations (id, workspace_id, owner_id, agent_id) VALUES (10, 1, 1, 90)`,
		`INSERT INTO cli_accounts (id, user_id, cli, slot, state, limits) VALUES (100, 1, 'claude', 1, 'connected', '[{"window":"plan"}]'), (101, 1, 'opencode', 1, 'connected', NULL)`,
		`INSERT INTO cli_sessions (conversation_id, account_id, session_id, used, skills_hash) VALUES (10, 100, 'session-one', 3, 'hash')`,
		`INSERT INTO cli_session_history (conversation_id, account_id, generation, session_id) VALUES (10, 100, 1, 'session-one')`,
		`INSERT INTO cli_switch_queue (user_id, position, account_id) VALUES (1, 1, 100), (1, 2, 101)`,
	} {
		f.exec(q)
	}
	generation := f.int(`SELECT generation FROM cli_accounts WHERE id = 100`)
	if _, err := Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	if got := f.int(`SELECT generation FROM cli_accounts WHERE id = 100`); got != generation {
		t.Errorf("the account's generation went from %d to %d", generation, got)
	}
	if f.text(`SELECT limits FROM cli_accounts WHERE id = 100`) != `[{"window":"plan"}]` || f.int(`SELECT count(*) FROM cli_accounts`) != 2 {
		t.Error("an account was changed by the rebuild")
	}
	if f.int(`SELECT count(*) FROM cli_sessions WHERE session_id = 'session-one' AND used = 3 AND skills_hash = 'hash' AND generation = ?`, generation) != 1 {
		t.Error("the conversation's session was lost")
	}
	if f.int(`SELECT count(*) FROM cli_session_history`) != 1 || f.int(`SELECT count(*) FROM cli_switch_queue`) != 2 {
		t.Error("the session history or the switching queue was lost")
	}
}

func TestAntigravityAccountIsPersonalAndNeverOnAComputer(t *testing.T) {
	f := newNodeFixture(t)
	f.exec(`INSERT INTO cli_accounts (id, user_id, cli, slot, state) VALUES (200, 1, 'antigravity', 1, 'connected')`)
	if f.int(`SELECT generation FROM cli_accounts WHERE id = 200`) <= 0 {
		t.Error("the new account got no generation")
	}
	for name, q := range map[string]string{
		"on a computer": `INSERT INTO cli_accounts (user_id, cli, slot, state, node_id) VALUES (1, 'antigravity', 2, 'connected', 1)`,
		"moved there":   `UPDATE cli_accounts SET node_id = 1 WHERE id = 200`,
		"with no slot":  `INSERT INTO cli_accounts (user_id, cli, state) VALUES (1, 'antigravity', 'connected')`,
		"another CLI":   `INSERT INTO cli_accounts (user_id, cli, slot, state) VALUES (1, 'gemini', 3, 'connected')`,
	} {
		if _, err := f.db.ExecContext(f.ctx, q); err == nil {
			t.Errorf("an Antigravity account %s was accepted", name)
		}
	}
}
