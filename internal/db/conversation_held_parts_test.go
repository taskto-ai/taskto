package db_test

import (
	"database/sql"
	"testing"

	"taskto.ai/taskto/internal/db/dbtest"
)

func sharedConversationBefore0319(t *testing.T) *sql.DB {
	t.Helper()
	return olderDatabase(t, 318,
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'owner@example.test', 'Owner', 'x'), (2, 'a@example.test', 'A', 'x'), (3, 'b@example.test', 'B', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, 1, 'admin'), (1, 2, 'member'), (1, 3, 'member')`,
		`INSERT INTO conversations (id, workspace_id, owner_id, agent_id) VALUES (10, 1, 1, 90)`,
		`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (10, 2, 'viewer', 1), (10, 3, 'viewer', 1)`,
		`UPDATE conversations SET owner_only_content = 1, reader_hold_from = 4 WHERE id = 10`,
	)
}

func TestAHeldConversationStartsWithNoChoiceAndNoNotice(t *testing.T) {
	sqlDB := sharedConversationBefore0319(t)
	if _, err := dbtest.Migrate(t.Context(), sqlDB); err != nil {
		t.Fatal(err)
	}
	var shown, notified sql.NullString
	var hold int64
	if err := sqlDB.QueryRowContext(t.Context(), `SELECT reader_parts_shown_at, held_parts_notified_at, reader_hold_from FROM conversations WHERE id = 10`).Scan(&shown, &notified, &hold); err != nil {
		t.Fatal(err)
	}
	if shown.Valid || notified.Valid || hold != 4 {
		t.Fatalf("after the upgrade: shown %v, notified %v, hold %d; want no choice, no notice, the hold kept", shown, notified, hold)
	}
}

func TestTheShowingEndsWithTheLastReader(t *testing.T) {
	sqlDB := sharedConversationBefore0319(t)
	if _, err := dbtest.Migrate(t.Context(), sqlDB); err != nil {
		t.Fatal(err)
	}
	shown := func() bool {
		var set bool
		if err := sqlDB.QueryRowContext(t.Context(), `SELECT reader_parts_shown_at IS NOT NULL FROM conversations WHERE id = 10`).Scan(&set); err != nil {
			t.Fatal(err)
		}
		return set
	}
	if _, err := sqlDB.ExecContext(t.Context(), `UPDATE conversations SET reader_parts_shown_at = '2026-12-18T00:00:00.000Z' WHERE id = 10`); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.ExecContext(t.Context(), `DELETE FROM conversation_members WHERE conversation_id = 10 AND user_id = 2`); err != nil {
		t.Fatal(err)
	}
	if !shown() {
		t.Fatal("the showing ended while a reader remained")
	}
	if _, err := sqlDB.ExecContext(t.Context(), `DELETE FROM conversation_members WHERE conversation_id = 10 AND user_id = 3`); err != nil {
		t.Fatal(err)
	}
	if shown() {
		t.Fatal("the showing outlived the last reader")
	}
}
