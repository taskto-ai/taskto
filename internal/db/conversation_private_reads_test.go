package db_test

import (
	"testing"
	"time"

	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

func TestAnOlderConversationHasNoRecordOfPrivateReadsAndANewOneStartsWithOne(t *testing.T) {
	sqlDB := olderDatabase(t, 411,
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'owner@example.test', 'Owner', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, 1, 'admin')`,
		`INSERT INTO conversations (id, workspace_id, owner_id, agent_id, has_messages, origin, origin_kind) VALUES
			(10, 1, 1, 90, 1, NULL, NULL), (11, 1, 1, 91, 0, NULL, NULL), (12, 1, 1, 92, 0, 'routine-run:1', 'routine')`,
	)
	if _, err := dbtest.Migrate(t.Context(), sqlDB); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.ExecContext(t.Context(), `INSERT INTO conversations (id, workspace_id, owner_id, agent_id) VALUES (13, 1, 1, 93)`); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int64]int{10: 0, 11: 0, 12: 0, 13: 1} {
		var rows int
		if err := sqlDB.QueryRowContext(t.Context(), `SELECT count(*) FROM conversation_private_reads
			WHERE conversation_id = ? AND was_read = 0 AND files_sent = 0 AND unrecorded = 0`, id).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		if rows != want {
			t.Errorf("conversation %d after the upgrade has %d rows, want %d", id, rows, want)
		}
	}
	if _, err := sqlDB.ExecContext(t.Context(), `DELETE FROM conversations WHERE id = 13`); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := sqlDB.QueryRowContext(t.Context(), `SELECT count(*) FROM conversation_private_reads`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d rows left after the conversation was deleted, %v", left, err)
	}
}

func TestOnlyChatsWithUnrecordedTextAreQueuedToBeSettled(t *testing.T) {
	sqlDB := olderDatabase(t, 411,
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'owner@example.test', 'Owner', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, 1, 'admin')`,
		`INSERT INTO conversations (id, workspace_id, owner_id, agent_id) VALUES (10, 1, 1, 90), (11, 1, 1, 91), (12, 1, 1, 92)`,
	)
	db.MigrateUpTo(t, sqlDB, 416)
	for _, q := range []string{
		`INSERT INTO conversations (id, workspace_id, owner_id, agent_id) VALUES (13, 1, 1, 93)`,
		`INSERT INTO conversation_private_reads (conversation_id, was_read, files_sent, unrecorded) VALUES (11, 1, 0, 1), (12, 0, 1, 1)`,
	} {
		if _, err := sqlDB.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := dbtest.Migrate(t.Context(), sqlDB); err != nil {
		t.Fatal(err)
	}
	queue := func() (ids string) {
		if err := sqlDB.QueryRowContext(t.Context(), `SELECT coalesce(group_concat(conversation_id), '') FROM (SELECT conversation_id FROM private_reads_to_settle ORDER BY 1)`).Scan(&ids); err != nil {
			t.Fatal(err)
		}
		return ids
	}
	if got := queue(); got != "10,12" {
		t.Fatalf("queued = %s, want the one with no record and the one with no read found yet", got)
	}
	if _, err := sqlDB.ExecContext(t.Context(), `DELETE FROM conversations WHERE id = 10`); err != nil {
		t.Fatal(err)
	}
	if got := queue(); got != "12" {
		t.Fatalf("after a chat was deleted = %s", got)
	}
}

func TestALargeDatabaseIsQueuedToBeSettledQuickly(t *testing.T) {
	const chats, limit = 200_000, 5 * time.Second
	sqlDB := olderDatabase(t, 411,
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'owner@example.test', 'Owner', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, 1, 'admin')`,
		`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 200000)
			INSERT INTO conversations (id, workspace_id, owner_id, agent_id, title) SELECT i, 1, 1, i, 'A conversation about something' FROM n`,
	)
	db.MigrateUpTo(t, sqlDB, 416)
	began := time.Now()
	db.MigrateUpTo(t, sqlDB, 417)
	took := time.Since(began)
	var queued int
	if err := sqlDB.QueryRowContext(t.Context(), `SELECT count(*) FROM private_reads_to_settle`).Scan(&queued); err != nil || queued != chats {
		t.Fatalf("%d chats are queued, %v; want %d", queued, err, chats)
	}
	t.Logf("%d chats queued in %s", chats, took)
	if took > limit {
		t.Fatalf("the upgrade took %s, want at most %s", took, limit)
	}
}
