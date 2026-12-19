package db_test

import (
	"database/sql"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/db/dbtest"
)

func conversationsBefore0308(t *testing.T) *sql.DB {
	t.Helper()
	return olderDatabase(t, 307,
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'owner@example.test', 'Owner', 'x'), (2, 'reader@example.test', 'Reader', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, 1, 'admin'), (1, 2, 'member')`,
		`INSERT INTO conversations (id, workspace_id, owner_id, agent_id) VALUES (10, 1, 1, 90), (11, 1, 1, 91)`,
		`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (10, 2, 'viewer', 1)`,
	)
}

func TestConversationsFromBeforeTheMarkAreUnclassifiedAndNewOnesAreNot(t *testing.T) {
	sqlDB := conversationsBefore0308(t)
	if _, err := dbtest.Migrate(t.Context(), sqlDB); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.ExecContext(t.Context(), `INSERT INTO conversations (id, workspace_id, owner_id, agent_id) VALUES (12, 1, 1, 92)`); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int64]int{10: 1, 11: 1, 12: 0} {
		var scan, marked int
		var hold sql.NullInt64
		if err := sqlDB.QueryRowContext(t.Context(), `SELECT owner_only_scan, owner_only_content, reader_hold_from FROM conversations WHERE id = ?`, id).Scan(&scan, &marked, &hold); err != nil {
			t.Fatal(err)
		}
		if scan != want || marked != 0 || hold.Valid {
			t.Fatalf("conversation %d after the upgrade: scan %d, marked %d, hold %v; want scan %d, unmarked, no hold", id, scan, marked, hold, want)
		}
	}
}

func TestAnUnclassifiedConversationCannotGainMembersAndAClassifiedOneCan(t *testing.T) {
	sqlDB := conversationsBefore0308(t)
	if _, err := dbtest.Migrate(t.Context(), sqlDB); err != nil {
		t.Fatal(err)
	}
	_, err := sqlDB.ExecContext(t.Context(), `INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (11, 2, 'viewer', 1)`)
	if err == nil || !strings.Contains(err.Error(), "only its owner may read") {
		t.Fatalf("a member added to an unclassified conversation = %v, want the owner-only refusal", err)
	}
	if _, err := sqlDB.ExecContext(t.Context(), `UPDATE conversations SET owner_only_scan = 0 WHERE id = 11`); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.ExecContext(t.Context(), `INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (11, 2, 'viewer', 1)`); err != nil {
		t.Fatalf("a member added to a classified conversation: %v", err)
	}
}

func TestTheMigrationKeepsTheMembersOfConversationsThatWereAlreadyShared(t *testing.T) {
	sqlDB := conversationsBefore0308(t)
	if _, err := dbtest.Migrate(t.Context(), sqlDB); err != nil {
		t.Fatal(err)
	}
	var members int
	if err := sqlDB.QueryRowContext(t.Context(), `SELECT count(*) FROM conversation_members WHERE conversation_id = 10`).Scan(&members); err != nil || members != 1 {
		t.Fatalf("members of the shared conversation = %d, %v; want 1", members, err)
	}
}
