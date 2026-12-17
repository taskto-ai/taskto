package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
)

const lastBeforeTheCopiesGo = 293

func TestTheFrozenCopiesOfTheAppsRecordsGoAndTheStoreKeepsEveryRecordAndHistoryEntry(t *testing.T) {
	ctx := context.Background()
	sqlDB := switchFixture(t)
	if _, err := migrate(ctx, sqlDB, upTo(t, lastBeforeTheCopiesGo)); err != nil {
		t.Fatal(err)
	}
	var rowCopies, historyCopies, history int
	if err := sqlDB.QueryRow(`SELECT (SELECT count(*) FROM app_rows_moved), (SELECT count(*) FROM app_row_history_moved), (SELECT count(*) FROM record_history)`).Scan(&rowCopies, &historyCopies, &history); err != nil || rowCopies == 0 || historyCopies == 0 || history == 0 {
		t.Fatalf("the fixture before the migration: %d row copies, %d history copies, %d history entries, %v", rowCopies, historyCopies, history, err)
	}
	stored := func() string {
		t.Helper()
		return fullRows(t, sqlDB, `SELECT * FROM records ORDER BY id`) +
			fullRows(t, sqlDB, `SELECT * FROM record_history ORDER BY id`) +
			fullRows(t, sqlDB, `SELECT * FROM record_collections ORDER BY id`) +
			fullRows(t, sqlDB, `SELECT * FROM sqlite_sequence WHERE name = 'records'`)
	}
	before := stored()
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
	var attributed int
	if err := sqlDB.QueryRow(`SELECT count(*) FROM records WHERE created_by = 1 OR updated_by = 1 OR deleted_by = 1`).Scan(&attributed); err != nil || attributed == 0 {
		t.Fatalf("records attributed to the account before its deletion: %d, %v", attributed, err)
	}
	var kept int
	if err := sqlDB.QueryRow(`SELECT count(*) FROM records`).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec(`DELETE FROM users WHERE id = 1`); err != nil {
		t.Fatalf("deleting an account after the copies went: %v", err)
	}
	var survived, still int
	if err := sqlDB.QueryRow(`SELECT count(*), count(*) FILTER (WHERE created_by = 1 OR updated_by = 1 OR deleted_by = 1) FROM records`).Scan(&survived, &still); err != nil {
		t.Fatal(err)
	}
	if survived != kept || still != 0 {
		t.Fatalf("after the account's deletion %d of %d records are left, %d still name it", survived, kept, still)
	}
	if _, err := sqlDB.Exec(`DELETE FROM apps WHERE id = 10`); err != nil {
		t.Fatalf("deleting an app after the copies went: %v", err)
	}
}

func fullRows(t *testing.T, sqlDB *sql.DB, query string) string {
	t.Helper()
	rows, err := sqlDB.Query(query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	out.WriteString(query + ": " + strings.Join(columns, ",") + "\n")
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&out, "%v\n", values)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}
