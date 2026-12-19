package db_test

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

func olderDatabase(t *testing.T, version int, statements ...string) *sql.DB {
	t.Helper()
	sqlDB, err := db.Open(t.Context(), filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db.MigrateUpTo(t, sqlDB, version)
	for _, q := range statements {
		if _, err := sqlDB.ExecContext(t.Context(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	return sqlDB
}

func TestUsageRowsBeforeModelAndFundingKeepTheirCountsAndGainUnknownDimensions(t *testing.T) {
	sqlDB := olderDatabase(t, 302,
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.com', 'A', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO agent_usage_daily (user_id, workspace_id, day, source, engine, input_tokens, output_tokens, turns) VALUES (1, 1, '2026-12-01', 'agent', 'provider-a', 12, 7, 3)`,
	)
	if _, err := dbtest.Migrate(t.Context(), sqlDB); err != nil {
		t.Fatal(err)
	}
	var model, funding string
	var input, output, turns int64
	var read, write sql.NullInt64
	err := sqlDB.QueryRowContext(t.Context(), `SELECT model, funding, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, turns FROM agent_usage_daily WHERE user_id = 1`).
		Scan(&model, &funding, &input, &output, &read, &write, &turns)
	if err != nil {
		t.Fatal(err)
	}
	if model != "" || funding != "" || input != 12 || output != 7 || turns != 3 || read.Valid || write.Valid {
		t.Fatalf("migrated row = %q %q %d %d %v %v %d, want the counts kept and the new dimensions unknown, never zero", model, funding, input, output, read, write, turns)
	}
}

func TestComputerTurnsBeforeTheirModelWasKeptGainTheDefaultModel(t *testing.T) {
	sqlDB := olderDatabase(t, 302,
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.test', 'A', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, 1, 'admin')`,
		`INSERT INTO conversations (id, workspace_id, owner_id, agent_id) VALUES (10, 1, 1, 90)`,
		`INSERT INTO nodes (id, user_id, identity, credential_hash, name, os, version, address, phrase, expires_at, confirmed_at)
			VALUES (1, 1, (SELECT cli_identity FROM users WHERE id = 1), randomblob(16), 'laptop', 'linux', 'v1', 'a', 'p', 1, 1)`,
		`INSERT INTO node_workspaces (node_id, workspace_id, user_id) VALUES (1, 1, 1)`,
		`INSERT INTO cli_accounts (id, user_id, cli, slot, state, node_id) VALUES (100, 1, 'claude', 1, 'connected', 1)`,
		`INSERT INTO node_turns (execution, turn_id, attempt, node_id, user_id, workspace_id, conversation_id, account_id, generation, cli, slot, started_at, deadline_at, tools_nonce)
			VALUES ('c10-t1', 'c10-t1', 1, 1, 1, 1, 10, 100, (SELECT generation FROM cli_accounts WHERE id = 100), 'claude', 1, 1700000000000, 1700001800000, 'nnnnnnnnnnnnnnnnnnnn')`,
	)
	if _, err := dbtest.Migrate(t.Context(), sqlDB); err != nil {
		t.Fatal(err)
	}
	var model string
	if err := sqlDB.QueryRowContext(t.Context(), `SELECT model FROM node_turns WHERE execution = 'c10-t1'`).Scan(&model); err != nil || model != "" {
		t.Fatalf("the migrated turn's model = %q, %v, want empty: the CLI's own default", model, err)
	}
	if _, err := sqlDB.ExecContext(t.Context(), `UPDATE node_turns SET model = ? WHERE execution = 'c10-t1'`, strings.Repeat("m", 257)); err == nil {
		t.Fatal("a model longer than the providers' limit was stored")
	}
}

func TestUsageRowsBeforeWorkspaceSpendKeepEverythingAndStillAddUp(t *testing.T) {
	sqlDB := olderDatabase(t, 309,
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.com', 'A', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO agent_usage_daily (user_id, workspace_id, day, source, engine, model, funding, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, turns)
			VALUES (1, 1, '2026-12-01', 'agent', 'provider-a', 'm', 'workspace_key', 12, 7, 3, NULL, 3)`,
		`INSERT INTO agent_usage_daily (user_id, workspace_id, day, source, engine, turns) VALUES (1, 1, '2026-12-01', 'cli', 'claude', 1)`,
	)
	if _, err := dbtest.Migrate(t.Context(), sqlDB); err != nil {
		t.Fatal(err)
	}
	var input, output, read, turns int64
	var write sql.NullInt64
	err := sqlDB.QueryRowContext(t.Context(), `SELECT input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, turns FROM agent_usage_daily WHERE user_id = 1 AND source = 'agent'`).
		Scan(&input, &output, &read, &write, &turns)
	if err != nil || input != 12 || output != 7 || read != 3 || write.Valid || turns != 3 {
		t.Fatalf("migrated row = %d %d %d %v %d, %v", input, output, read, write, turns, err)
	}
	var unknown sql.NullInt64
	if err := sqlDB.QueryRowContext(t.Context(), `SELECT input_tokens FROM agent_usage_daily WHERE source = 'cli'`).Scan(&unknown); err != nil || unknown.Valid {
		t.Fatalf("an unknown count became %v, %v", unknown, err)
	}
	insert := `INSERT INTO agent_usage_daily (user_id, workspace_id, day, source, engine, model, funding, turns) VALUES (?, 1, '2026-12-01', 'agent', 'provider-a', 'm', 'workspace_key', 1)`
	if _, err := sqlDB.ExecContext(t.Context(), insert, 1); err == nil {
		t.Fatal("a second row with a person's key was accepted")
	}
	workspace := `INSERT INTO agent_usage_daily (user_id, workspace_id, day, source, engine, model, funding, turns) VALUES (NULL, 1, '2026-12-01', 'embeddings', 'e', 'm', 'workspace_key', 1)`
	if _, err := sqlDB.ExecContext(t.Context(), workspace); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.ExecContext(t.Context(), workspace); err == nil {
		t.Fatal("a second workspace row with the same key was accepted: NULL users must not be distinct")
	}
	if _, err := sqlDB.ExecContext(t.Context(), `INSERT INTO agent_usage_daily (user_id, workspace_id, day, source, engine) VALUES (NULL, 1, '2026-12-02', 'dictation', 'api')`); err == nil {
		t.Fatal("a person's source with no person was accepted")
	}
}
