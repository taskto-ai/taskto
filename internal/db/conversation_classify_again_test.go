package db_test

import (
	"database/sql"
	"testing"
	"time"

	"taskto.ai/taskto/internal/db/dbtest"
)

func conversationsBefore0403(t *testing.T, more ...string) *sql.DB {
	t.Helper()
	return olderDatabase(t, 400, append([]string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'owner@example.test', 'Owner', 'x'), (2, 'reader@example.test', 'Reader', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, 1, 'admin'), (1, 2, 'member')`,
	}, more...)...)
}

func TestEveryUnmarkedConversationIsClassifiedAgainAndAMarkedOneIsLeftAlone(t *testing.T) {
	sqlDB := conversationsBefore0403(t,
		`INSERT INTO conversations (id, workspace_id, owner_id, agent_id, owner_only_content, reader_hold_from) VALUES (10, 1, 1, 90, 0, NULL), (11, 1, 1, 91, 1, 4), (12, 1, 1, 92, 0, NULL), (14, 1, 1, 94, 0, NULL), (15, 1, 1, 95, 0, NULL)`,
		`UPDATE conversations SET owner_only_scan = 1 WHERE id = 14`,
		`INSERT INTO skill_folders (conversation_id, space_id, generation, folder) VALUES (15, 7, 1, 'work')`,
		`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (12, 2, 'viewer', 1)`,
	)
	if _, err := dbtest.Migrate(t.Context(), sqlDB); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.ExecContext(t.Context(), `INSERT INTO conversations (id, workspace_id, owner_id, agent_id) VALUES (13, 1, 1, 93)`); err != nil {
		t.Fatal(err)
	}
	type state struct{ pending, marked, hold, members, copy int }
	for id, want := range map[int64]state{10: {pending: 1}, 11: {marked: 1, hold: 4}, 12: {pending: 1, members: 1}, 13: {}, 14: {pending: 1, copy: 1}, 15: {marked: 1}} {
		var got state
		if err := sqlDB.QueryRowContext(t.Context(), `SELECT owner_only_scan, owner_only_content, coalesce(reader_hold_from, 0),
			(SELECT count(*) FROM conversation_members WHERE conversation_id = c.id), unchecked_copy FROM conversations c WHERE id = ?`, id).Scan(&got.pending, &got.marked, &got.hold, &got.members, &got.copy); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("conversation %d after the upgrade = %+v, want %+v", id, got, want)
		}
	}
}

func TestALargeDatabaseIsQueuedForClassificationQuickly(t *testing.T) {
	const conversations, limit = 200_000, 5 * time.Second
	sqlDB := conversationsBefore0403(t, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 200000)
		INSERT INTO conversations (id, workspace_id, owner_id, agent_id, title) SELECT i, 1, 1, i, 'A conversation about something' FROM n`)
	began := time.Now()
	if _, err := dbtest.Migrate(t.Context(), sqlDB); err != nil {
		t.Fatal(err)
	}
	took := time.Since(began)
	var pending int
	if err := sqlDB.QueryRowContext(t.Context(), `SELECT count(*) FROM conversations WHERE owner_only_scan = 1`).Scan(&pending); err != nil || pending != conversations {
		t.Fatalf("%d conversations are queued, %v; want %d", pending, err, conversations)
	}
	t.Logf("%d conversations queued in %s", conversations, took)
	if took > limit {
		t.Fatalf("the upgrade took %s, want at most %s", took, limit)
	}
}
