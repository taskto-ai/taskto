package db

import (
	"context"
	"testing"
)

const lastBeforeTheCopiesGo = 293

func TestTheFrozenCopiesOfTheAppsRecordsGoAndTheStoreKeepsEveryRecordAndHistoryEntry(t *testing.T) {
	ctx := context.Background()
	sqlDB := switchFixture(t)
	if _, err := migrate(ctx, sqlDB, upTo(t, lastBeforeTheCopiesGo)); err != nil {
		t.Fatal(err)
	}
	var copies int
	if err := sqlDB.QueryRow(`SELECT (SELECT count(*) FROM app_rows_moved) + (SELECT count(*) FROM app_row_history_moved)`).Scan(&copies); err != nil || copies == 0 {
		t.Fatalf("the copies before the migration: %d, %v", copies, err)
	}
	stored := func() string {
		t.Helper()
		var got string
		if err := sqlDB.QueryRow(`SELECT
			(SELECT count(*) || ':' || coalesce(group_concat(id || '/' || version || '/' || data, ','), '') FROM (SELECT * FROM records ORDER BY id)) || ' ' ||
			(SELECT count(*) || ':' || coalesce(group_concat(id || '/' || record_id || '/' || version || '/' || op || '/' || data, ','), '') FROM (SELECT * FROM record_history ORDER BY id)) || ' ' ||
			(SELECT count(*) FROM record_collections WHERE app_id IS NOT NULL) || ' ' ||
			(SELECT seq FROM sqlite_sequence WHERE name = 'records')`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	before := stored()
	if before[:2] == "0:" {
		t.Fatalf("the fixture has no records: %s", before)
	}
	if _, err := Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	if after := stored(); after != before {
		t.Fatalf("the store after the migration:\n%s\nwas\n%s", after, before)
	}
	var left int
	if err := sqlDB.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name LIKE '%app_row%' OR sql LIKE '%app_row%'`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d schema objects still name the apps' old tables, %v", left, err)
	}
	var seq int
	if err := sqlDB.QueryRow(`SELECT count(*) FROM sqlite_sequence WHERE name LIKE 'app_row%'`).Scan(&seq); err != nil || seq != 0 {
		t.Fatalf("%d counters of the old tables remain, %v", seq, err)
	}
	rows, err := sqlDB.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if rows.Next() {
		t.Fatal("a foreign key is broken after the migration")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec(`DELETE FROM apps WHERE id = 10`); err != nil {
		t.Fatalf("deleting an app after the copies went: %v", err)
	}
	if _, err := sqlDB.Exec(`DELETE FROM users WHERE id = 1`); err != nil {
		t.Fatalf("deleting an account after the copies went: %v", err)
	}
}
