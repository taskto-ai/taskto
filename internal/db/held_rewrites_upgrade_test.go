package db_test

import (
	"context"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/db"
)

func TestAPurgeThatRewroteHistoryBeforeTheHeldCountIsMarkedUnknown(t *testing.T) {
	ctx := context.Background()
	sqlDB, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db.MigrateUpTo(t, sqlDB, 367)
	for _, q := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.test', 'A', 'x'), (2, 'b@example.test', 'B', 'x'), (3, 'c@example.test', 'C', 'x')`,
		`INSERT INTO account_deletions (user_id, requested_at, purge_at) VALUES
			(1, '2026-01-01T00:00:00.000Z', '2026-01-15T00:00:00.000Z'),
			(2, '2026-01-01T00:00:00.000Z', '2026-01-15T00:00:00.000Z'),
			(3, '2026-01-01T00:00:00.000Z', '2026-01-15T00:00:00.000Z')`,
		`INSERT INTO purge_anonymized (user_id, space_id, commits) VALUES (1, 9, 3), (2, 9, 0)`,
	} {
		if _, err := sqlDB.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := db.Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	got := map[int64]int64{}
	rows, err := sqlDB.QueryContext(ctx, `SELECT user_id, held_rewrites_unknown FROM account_deletions`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var user, unknown int64
		if err := rows.Scan(&user, &unknown); err != nil {
			t.Fatal(err)
		}
		got[user] = unknown
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if got[1] != 1 || got[2] != 0 || got[3] != 0 {
		t.Fatalf("held_rewrites_unknown by account = %v, want only the one with rewritten commits marked", got)
	}
}
