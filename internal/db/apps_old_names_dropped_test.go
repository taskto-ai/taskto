package db

import (
	"context"
	"database/sql"
	"strings"
	"testing"
)

func TestTheAppsOldNamesAndTheirCounterAreGoneAndTheStoreKeepsGivingNewIds(t *testing.T) {
	ctx := context.Background()
	sqlDB := switchFixture(t)
	if _, err := migrate(ctx, sqlDB, upTo(t, 156)); err != nil {
		t.Fatal(err)
	}
	var before int64
	if err := sqlDB.QueryRow(`SELECT seq FROM sqlite_sequence WHERE name = 'records'`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if _, err := migrate(ctx, sqlDB, upTo(t, 157)); err != nil {
		t.Fatal(err)
	}
	rows, err := sqlDB.Query(`SELECT type || ' ' || name FROM sqlite_master
		WHERE (sql LIKE '%app_row%' OR name IN ('app_rows', 'app_row_history', 'app_row_ids'))
		  AND tbl_name NOT IN ('app_rows_moved', 'app_row_history_moved') ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var left []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		left = append(left, s)
	}
	if len(left) > 0 {
		t.Fatalf("still naming the apps' old tables:\n%s", strings.Join(left, "\n"))
	}
	var moved, history int
	if err := sqlDB.QueryRow(`SELECT (SELECT count(*) FROM app_rows_moved), (SELECT count(*) FROM app_row_history_moved)`).Scan(&moved, &history); err != nil || moved == 0 || history == 0 {
		t.Fatalf("the frozen copies: %d rows, %d history entries, %v", moved, history, err)
	}
	var id int64
	if err := sqlDB.QueryRow(`INSERT INTO records (collection_id, data, declared)
		SELECT id, '{}', version FROM record_collections WHERE app_id = 10 AND name = 'records' RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	var top sql.NullInt64
	if err := sqlDB.QueryRow(`SELECT max(id) FROM records WHERE id <> ?`, id).Scan(&top); err != nil {
		t.Fatal(err)
	}
	if id <= before || id <= top.Int64 {
		t.Fatalf("a new record took id %d, at or under the counter %d or an existing id %d", id, before, top.Int64)
	}
}
