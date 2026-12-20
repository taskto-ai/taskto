package db_test

import (
	"testing"

	"taskto.ai/taskto/internal/db/dbtest"
)

func TestActivityRowsBeforeApprovalsSurviveTheRebuiltCheckAndAnUnknownKindIsRefused(t *testing.T) {
	sqlDB := olderDatabase(t, 327,
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.com', 'A', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO agent_activity_daily (user_id, workspace_id, day, kind, name, count) VALUES
			(1, 1, '2026-12-01', 'tool', 'read_doc', 4), (1, 1, '2026-12-01', 'denial', 'tool_class_denied', 2)`,
	)
	if _, err := dbtest.Migrate(t.Context(), sqlDB); err != nil {
		t.Fatal(err)
	}
	var rows, total int64
	if err := sqlDB.QueryRowContext(t.Context(), `SELECT count(*), sum(count) FROM agent_activity_daily WHERE user_id = 1 AND day = '2026-12-01'`).Scan(&rows, &total); err != nil || rows != 2 || total != 6 {
		t.Fatalf("migrated rows = %d, %d, %v", rows, total, err)
	}
	for _, kind := range []string{"approval_asked", "approval_allowed", "approval_denied", "approval_expired", "approval_unavailable", "approval_busy"} {
		if _, err := sqlDB.ExecContext(t.Context(), `INSERT INTO agent_activity_daily (user_id, workspace_id, day, kind, name, count) VALUES (1, 1, '2026-12-02', ?, 'write', 1)`, kind); err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
	}
	for name, q := range map[string]string{
		"unknown kind":             `INSERT INTO agent_activity_daily (user_id, workspace_id, day, kind, name, count) VALUES (1, 1, '2026-12-03', 'approval_other', 'write', 1)`,
		"a tool's name as a class": `INSERT INTO agent_activity_daily (user_id, workspace_id, day, kind, name, count) VALUES (1, 1, '2026-12-03', 'approval_asked', 'write_doc', 1)`,
		"the read class":           `INSERT INTO agent_activity_daily (user_id, workspace_id, day, kind, name, count) VALUES (1, 1, '2026-12-03', 'approval_asked', 'read', 1)`,
	} {
		if _, err := sqlDB.ExecContext(t.Context(), q); err == nil {
			t.Errorf("%s was stored", name)
		}
	}
}
