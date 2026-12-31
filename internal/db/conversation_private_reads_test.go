package db_test

import (
	"testing"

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
