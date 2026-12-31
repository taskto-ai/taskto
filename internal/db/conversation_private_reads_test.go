package db_test

import (
	"testing"

	"taskto.ai/taskto/internal/db/dbtest"
)

func TestAnOlderConversationMayHaveReadThePrivateSpaceAndANewOneSaysSo(t *testing.T) {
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
	if _, err := sqlDB.ExecContext(t.Context(), `INSERT INTO conversations (id, workspace_id, owner_id, agent_id, private_reads) VALUES (13, 1, 1, 93, 0), (14, 1, 1, 94, 2)`); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int64]int{10: 1, 11: 1, 12: 1, 13: 0, 14: 2} {
		var got int
		if err := sqlDB.QueryRowContext(t.Context(), `SELECT private_reads FROM conversations WHERE id = ?`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("conversation %d after the upgrade = %d, want %d", id, got, want)
		}
	}
}
