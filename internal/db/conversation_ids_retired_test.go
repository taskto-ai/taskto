package db_test

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

func openAt(t *testing.T, file string) *sql.DB {
	t.Helper()
	sqlDB, err := db.Open(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return sqlDB
}

func conversationWorld(t *testing.T, migrate func(sqlDB *sql.DB)) *sql.DB {
	t.Helper()
	sqlDB := openAt(t, filepath.Join(t.TempDir(), db.FileName))
	migrate(sqlDB)
	execAll(t, sqlDB,
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.com', 'A', 'x'), (2, 'b@example.com', 'B', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One'), (2, 'Two')`,
		`INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, 1, 'admin'), (1, 2, 'member'), (2, 1, 'admin'), (2, 2, 'member')`,
		`INSERT INTO conversations (id, workspace_id, owner_id, agent_id) VALUES (3, 1, 1, 30), (7, 2, 2, 70), (8, 2, 2, 80), (9, 2, 2, 90)`)
	return sqlDB
}

func currentWorld(t *testing.T) *sql.DB {
	t.Helper()
	return conversationWorld(t, func(sqlDB *sql.DB) {
		if _, err := dbtest.Migrate(t.Context(), sqlDB); err != nil {
			t.Fatal(err)
		}
	})
}

func execAll(t *testing.T, sqlDB *sql.DB, statements ...string) {
	t.Helper()
	for _, q := range statements {
		if _, err := sqlDB.ExecContext(t.Context(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func nextConversation(t *testing.T, sqlDB *sql.DB) int64 {
	t.Helper()
	var id int64
	if err := sqlDB.QueryRowContext(t.Context(), `INSERT INTO conversations (id, workspace_id, owner_id, agent_id)
		VALUES ((SELECT id FROM next_conversation), 1, 1, 1000) RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestADeletedConversationsIDIsNeverGivenAgain(t *testing.T) {
	for name, statements := range map[string][]string{
		"deleted alone":                 {`DELETE FROM conversations WHERE id = 9`},
		"deleted from the trash":        {`UPDATE conversations SET trashed_at = 1 WHERE id = 9`, `DELETE FROM conversations WHERE id = 9`},
		"deleted by owner":              {`DELETE FROM conversations WHERE owner_id = 2`},
		"deleted in batches":            {`DELETE FROM conversations WHERE id IN (SELECT id FROM conversations WHERE workspace_id = 2 ORDER BY id LIMIT 2)`, `DELETE FROM conversations WHERE id IN (SELECT id FROM conversations WHERE workspace_id = 2 ORDER BY id LIMIT 2)`},
		"deleted highest first":         {`DELETE FROM conversations WHERE id = 9`, `DELETE FROM conversations WHERE id = 7`, `DELETE FROM conversations WHERE id = 8`},
		"cascade from the workspace":    {`DELETE FROM workspaces WHERE id = 2`},
		"every conversation is deleted": {`DELETE FROM conversations`},
	} {
		t.Run(name, func(t *testing.T) {
			sqlDB := currentWorld(t)
			execAll(t, sqlDB, statements...)
			var left int
			if err := sqlDB.QueryRow(`SELECT count(*) FROM conversations WHERE id = 9`).Scan(&left); err != nil || left != 0 {
				t.Fatalf("%d left, %v", left, err)
			}
			if id := nextConversation(t, sqlDB); id != 10 {
				t.Fatalf("the next conversation has id %d, want 10", id)
			}
		})
	}
}

func TestARolledBackDeleteRetiresNoID(t *testing.T) {
	sqlDB := currentWorld(t)
	tx, err := sqlDB.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`DELETE FROM conversations`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var floor int64
	if err := sqlDB.QueryRow(`SELECT last_id FROM conversation_purge_floor`).Scan(&floor); err != nil || floor != 0 {
		t.Fatalf("floor = %d, %v", floor, err)
	}
}

func scheduledFor(kind, key string) string {
	return fmt.Sprintf(`INSERT INTO scheduled_jobs (kind, user_id, workspace_id, dedupe_key, run_at, created_at, updated_at) VALUES ('%s', 1, 1, '%s', '2026-12-01T00:00:00.000Z', '2026-12-01T00:00:00.000Z', '2026-12-01T00:00:00.000Z')`, kind, key)
}

func TestTheUpgradeRetiresTheIDsOfConversationsDeletedBeforeIt(t *testing.T) {
	before := conversationWorld(t, func(sqlDB *sql.DB) { db.MigrateUpTo(t, sqlDB, 385) })
	execAll(t, before, `DELETE FROM conversations WHERE owner_id = 2`,
		`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (100, 1, 'shared', 'Team')`,
		`INSERT INTO boards (id, space_id, kind, name) VALUES (100, 100, 'team', 'B')`,
		`INSERT INTO cards (id, board_id, title, col, rank) VALUES (1, 100, 'T', 'todo', 'a')`)
	for name, tc := range map[string]struct {
		left string
		want int64
	}{
		"nothing names it":     {`SELECT 1`, 4},
		"an audit event":       {`INSERT INTO audit_events (workspace_id, action, target_type, target_id) VALUES (1, 'conversation_shared', 'conversation', 9), (1, 'space_created', 'space', 500)`, 10},
		"a CLI copy to expire": {`INSERT INTO cli_expiry (conversation_id, user_id, identity, workspace_id) VALUES (9, 1, 'x', 1)`, 10},
		"a turn an app started": {`INSERT INTO apps (id, space_id, name, definition) VALUES (1, (SELECT min(id) FROM spaces), 'A', '{}');
			INSERT INTO app_agent_turns (effect_id, app_id, record_id, user_id, provider, model_id, conversation_id, submission_id, state, created_at)
			VALUES (1, 1, 1, 1, 'p', 'm', 9, 1, 'started', 'now')`, 10},
		"a turn on a paired computer": {`DROP TRIGGER node_turns_admit; DROP TRIGGER node_turns_pin;
			INSERT INTO nodes (id, user_id, identity, credential_hash, name, os, version, address, phrase, expires_at, confirmed_at)
			VALUES (1, 1, (SELECT cli_identity FROM users WHERE id = 1), randomblob(16), 'laptop', 'linux', 'v1', 'a', 'p', 1, 1);
			INSERT INTO node_turns (execution, turn_id, node_id, user_id, workspace_id, conversation_id, account_id, generation, cli, slot, started_at, deadline_at, tools_nonce)
			VALUES ('t', 't', 1, 1, 1, 9, 1, 1, 'claude', 1, 1000, 3601000, 'nnnnnnnnnnnnnnnnnnnn')`, 10},
		"a board card":        {`INSERT INTO card_links (card_id, kind, target) VALUES (1, 'conversation', '9'), (1, 'doc', '500')`, 10},
		"a notification":      {`INSERT INTO notifications (user_id, workspace_id, kind, ref) VALUES (1, 1, 'k', '{"conversation":9,"conversation_runtime":500}'), (1, 1, 'k', '{"card":500}')`, 10},
		"a cleanup to run":    {scheduledFor("cli.files.cleanup", "9"), 10},
		"a limit to wait for": {scheduledFor("conversation.limit", "9"), 10},
		"another kind of job": {scheduledFor("conversation.children", "9"), 4},
		"the longest id":      {`INSERT INTO card_links (card_id, kind, target) VALUES (1, 'conversation', '999999999999999')`, 1000000000000000},
		"numbers never given": {`INSERT INTO card_links (card_id, kind, target) VALUES (1, 'conversation', '1000000000000000'), (1, 'conversation', '9223372036854775807'), (1, 'conversation', '9999999999999999999');
			INSERT INTO notifications (user_id, workspace_id, kind, ref) VALUES (1, 1, 'k', '{"conversation":9223372036854775807}'), (1, 1, 'k', '{"conversation":99999999999999999999}'), (1, 1, 'k', '{"conversation":"9"}'), (1, 1, 'k', '{"conversation":9.5}'), (1, 1, 'k', '[]');
			INSERT INTO audit_events (workspace_id, action, target_type, target_id) VALUES (1, 'conversation_shared', 'conversation', 9223372036854775807);
			INSERT INTO cli_expiry (conversation_id, user_id, identity, workspace_id) VALUES (9223372036854775807, 1, 'x', 1);
			` + scheduledFor("conversation.limit", "9223372036854775807"), 4},
		"a retired id stays": {`UPDATE conversation_purge_floor SET last_id = 40`, 41},
	} {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), db.FileName)
			if _, err := before.ExecContext(t.Context(), `VACUUM INTO ?`, file); err != nil {
				t.Fatal(err)
			}
			sqlDB := openAt(t, file)
			execAll(t, sqlDB, tc.left)
			db.MigrateUpTo(t, sqlDB, 386)
			if id := nextConversation(t, sqlDB); id != tc.want {
				t.Fatalf("the next conversation has id %d, want %d", id, tc.want)
			}
		})
	}
}
