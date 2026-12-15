package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestRecordAttributionIsFilledFromTheHistory(t *testing.T) {
	ctx := context.Background()
	sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := migrate(ctx, sqlDB, upTo(t, 151)); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.com', 'A', 'x'), (2, 'b@example.com', 'B', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (1, 1, 'shared', 'Team')`,
		`INSERT INTO record_collections (id, space_id, space_generation, name, version, declaration)
			SELECT 1, 1, generation, 'bills', 1, '{"fields":{},"scope":"all"}' FROM spaces WHERE id = 1`,
		`INSERT INTO records (id, collection_id, data, declared, created_by, version) VALUES (5, 1, '{}', 1, 1, 2)`,
		`INSERT INTO records (id, collection_id, data, declared, created_by, version, deleted_at, deleted_by) VALUES (6, 1, '{}', 1, 1, 2, '2026-12-02T00:00:00.000Z', 2)`,
		`INSERT INTO record_history (record_id, collection_id, op, data, version, created_by, actor, via) VALUES
			(5, 1, 'create', '{}', 1, 1, 1, 'cli'), (5, 1, 'update', '{}', 2, 1, 2, 'agent'),
			(6, 1, 'create', '{}', 1, 1, 1, 'api'), (6, 1, 'delete', '{}', 2, 1, 2, 'routine')`,
		`INSERT INTO records (id, collection_id, data, declared, created_by, version) VALUES (7, 1, '{}', 1, 1, 3), (8, 1, '{}', 1, 2, 1)`,
		`INSERT INTO record_history (record_id, collection_id, op, data, version, created_by, actor, via) VALUES
			(7, 1, 'create', '{}', 1, 1, 1, 'cli'), (7, 1, 'delete', '{}', 2, 1, 2, 'agent'), (7, 1, 'restore', '{}', 3, 1, 2, 'routine')`,
	} {
		if _, err := sqlDB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := migrate(ctx, sqlDB, upTo(t, 152)); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int][4]string{5: {"cli", "agent", "2", ""}, 6: {"api", "api", "1", "routine"}, 7: {"cli", "routine", "2", ""}, 8: {"", "", "0", ""}} {
		var created, updated, deleted sql.NullString
		var by sql.NullInt64
		if err := sqlDB.QueryRowContext(ctx, `SELECT created_via, updated_via, updated_by, deleted_via FROM records WHERE id = ?`, id).
			Scan(&created, &updated, &by, &deleted); err != nil {
			t.Fatal(err)
		}
		if created.String != want[0] || updated.String != want[1] || by.Int64 != int64(want[2][0]-'0') || deleted.String != want[3] {
			t.Errorf("record %d: %s %s %d %s; want %v", id, created.String, updated.String, by.Int64, deleted.String, want)
		}
	}
}
