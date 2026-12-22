package db_test

import (
	"testing"

	"taskto.ai/taskto/internal/db/dbtest"
)

func TestActivityRowsBeforeCloudFileCountsSurviveAndOnlyAKnownSourceIsStored(t *testing.T) {
	sqlDB := olderDatabase(t, 364,
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.com', 'A', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO agent_activity_daily (user_id, workspace_id, day, kind, name, count) VALUES
			(1, 1, '2026-12-01', 'tool', 'read_file', 4), (1, 1, '2026-12-01', 'denial', 'tool_class_denied', 2),
			(1, 1, '2026-12-01', 'approval_busy', 'external', 3)`,
	)
	if _, err := dbtest.Migrate(t.Context(), sqlDB); err != nil {
		t.Fatal(err)
	}
	var rows, total int64
	if err := sqlDB.QueryRowContext(t.Context(), `SELECT count(*), sum(count) FROM agent_activity_daily WHERE user_id = 1 AND day = '2026-12-01'`).Scan(&rows, &total); err != nil || rows != 3 || total != 9 {
		t.Fatalf("migrated rows = %d, %d, %v", rows, total, err)
	}
	for _, kind := range []string{"file_list", "file_search", "file_read", "file_send"} {
		for _, source := range []string{"google_drive", "microsoft_files"} {
			if _, err := sqlDB.ExecContext(t.Context(), `INSERT INTO agent_activity_daily (user_id, workspace_id, day, kind, name, count) VALUES (1, 1, '2026-12-02', ?, ?, 1)`, kind, source); err != nil {
				t.Fatalf("%s %s: %v", kind, source, err)
			}
		}
	}
	for name, q := range map[string]string{
		"an unknown file use":      `INSERT INTO agent_activity_daily (user_id, workspace_id, day, kind, name, count) VALUES (1, 1, '2026-12-03', 'file_download', 'google_drive', 1)`,
		"a file name as a source":  `INSERT INTO agent_activity_daily (user_id, workspace_id, day, kind, name, count) VALUES (1, 1, '2026-12-03', 'file_read', 'Q4 plan.docx', 1)`,
		"a reference as a source":  `INSERT INTO agent_activity_daily (user_id, workspace_id, day, kind, name, count) VALUES (1, 1, '2026-12-03', 'file_read', 'drive:7:abc', 1)`,
		"another provider":         `INSERT INTO agent_activity_daily (user_id, workspace_id, day, kind, name, count) VALUES (1, 1, '2026-12-03', 'file_search', 'stripe', 1)`,
		"a file source as a class": `INSERT INTO agent_activity_daily (user_id, workspace_id, day, kind, name, count) VALUES (1, 1, '2026-12-03', 'approval_asked', 'google_drive', 1)`,
	} {
		if _, err := sqlDB.ExecContext(t.Context(), q); err == nil {
			t.Errorf("%s was stored", name)
		}
	}
}
