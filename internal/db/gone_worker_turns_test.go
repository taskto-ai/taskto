package db

import (
	"path/filepath"
	"testing"
)

func TestThePurgesReasonOutlivesTheMigrationThatAddsOne(t *testing.T) {
	ctx := t.Context()
	sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := migrate(ctx, sqlDB, upTo(t, 408)); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO workspaces (id, name, created_at) VALUES (11, 'Cancelled', '2026-01-01T00:00:00.000Z'), (12, 'Purging', '2026-01-01T00:00:00.000Z'), (13, 'Purged', '2026-01-01T00:00:00.000Z'), (14, 'Free', '2026-01-01T00:00:00.000Z')`,
		`INSERT INTO workspace_deletions (id, workspace_id, workspace_created_at, requested_at, purge_after)
			SELECT id, id, created_at, '2026-02-01T00:00:00.000Z', '2026-03-01T00:00:00.000Z' FROM workspaces WHERE id > 10`,
		`UPDATE workspace_deletions SET purge_blocked = 'backup_pending' WHERE id = 11`,
		`UPDATE workspace_deletions SET state = 'cancelled', cancelled_at = '2026-02-02T00:00:00.000Z' WHERE id = 11`,
		`UPDATE workspace_deletions SET state = 'purging', purge_started_at = '2026-03-02T00:00:00.000Z', purge_blocked = 'cleanups_pending' WHERE id IN (12, 13)`,
		`UPDATE workspace_deletions SET state = 'purged', purged_at = '2026-03-03T00:00:00.000Z' WHERE id = 13`,
	} {
		if _, err := sqlDB.ExecContext(ctx, query); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	if _, err := migrate(ctx, sqlDB, upTo(t, 409)); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int]string{11: "backup_pending", 12: "cleanups_pending", 13: "cleanups_pending", 14: ""} {
		var got string
		if err := sqlDB.QueryRowContext(ctx, `SELECT coalesce(purge_blocked, '') FROM workspace_deletions WHERE id = ?`, id).Scan(&got); err != nil || got != want {
			t.Errorf("request %d: %q, %v, want %q", id, got, err, want)
		}
	}
	if _, err := sqlDB.ExecContext(ctx, `UPDATE workspace_deletions SET purge_blocked = 'cli_worker_away' WHERE id = 12`); err != nil {
		t.Error(err)
	}
	if _, err := sqlDB.ExecContext(ctx, `UPDATE workspace_deletions SET purge_blocked = 'another' WHERE id = 12`); err == nil {
		t.Error("a reason outside the list was stored")
	}
}
