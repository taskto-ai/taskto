package db

import (
	"context"
	"path/filepath"
	"testing"
)

func TestRecordTombstonesKeepTheHistoryAndItsBytes(t *testing.T) {
	ctx := context.Background()
	sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := migrate(ctx, sqlDB, upTo(t, 150)); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.com', 'A', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (1, 1, 'shared', 'Team')`,
		`INSERT INTO record_collections (id, space_id, space_generation, name, version, declaration)
			SELECT 1, 1, generation, 'bills', 1, '{"fields":{},"scope":"all"}' FROM spaces WHERE id = 1`,
		`INSERT INTO records (id, collection_id, data, declared, created_by) VALUES (5, 1, '{"n":"A"}', 1, 1)`,
		`INSERT INTO record_history (id, record_id, collection_id, op, data, version, created_by, actor, via, at) VALUES
			(7, 5, 1, 'create', '{"n":"A"}', 1, 1, 1, 'cli', '2026-12-01T10:00:00.000Z'),
			(8, 6, 1, 'delete', '{"n":"gone"}', 1, 1, 1, 'api', '2026-12-01T11:00:00.000Z')`,
	} {
		if _, err := sqlDB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	var before int64
	if err := sqlDB.QueryRowContext(ctx, `SELECT stored_bytes FROM record_collections WHERE id = 1`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if _, err := migrate(ctx, sqlDB, upTo(t, 151)); err != nil {
		t.Fatal(err)
	}
	var kept int
	if err := sqlDB.QueryRowContext(ctx, `SELECT count(*) FROM record_history WHERE (id, record_id, op, via, at) IN
		(VALUES (7, 5, 'create', 'cli', '2026-12-01T10:00:00.000Z'), (8, 6, 'delete', 'api', '2026-12-01T11:00:00.000Z'))`).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if kept != 2 {
		t.Fatalf("history rows kept: %d", kept)
	}
	var after int64
	if err := sqlDB.QueryRowContext(ctx, `SELECT stored_bytes FROM record_collections WHERE id = 1`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatalf("stored bytes went from %d to %d", before, after)
	}
	for _, q := range []string{
		`INSERT INTO record_history (record_id, collection_id, op, data, version, via) VALUES (5, 1, 'restore', '{"n":"A"}', 3, 'app')`,
		`DELETE FROM record_history WHERE id = 8`,
		`UPDATE records SET deleted_at = '2026-12-02T00:00:00.000Z', deleted_by = 1 WHERE id = 5`,
	} {
		if _, err := sqlDB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	var stored, sum int64
	if err := sqlDB.QueryRowContext(ctx, `SELECT stored_bytes, (SELECT sum(length(data)) FROM records) + (SELECT sum(length(data)) FROM record_history)
		FROM record_collections WHERE id = 1`).Scan(&stored, &sum); err != nil {
		t.Fatal(err)
	}
	if stored != sum {
		t.Fatalf("stored bytes %d after a restore entry and a removed history row; the rows hold %d", stored, sum)
	}
}
