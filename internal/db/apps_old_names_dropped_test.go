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
	if _, err := Migrate(ctx, sqlDB); err != nil {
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

func TestAnAppsRecordsAndHistoryKeepTheRulesOfTheOldTables(t *testing.T) {
	ctx := context.Background()
	sqlDB := switchFixture(t)
	if _, err := Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO record_collections (id, space_id, space_generation, name, version, declaration)
			SELECT 900, 1, generation, 'plain', 1, '{"fields":{},"scope":"all"}' FROM spaces WHERE id = 1`,
		`INSERT INTO records (id, collection_id, data, declared, created_by, version) VALUES (2000000900, 900, '{"a":1}', 1, 1, 2)`,
		`INSERT INTO record_history (record_id, collection_id, op, data, version, created_by, actor, via) VALUES (2000000900, 900, 'create', '{"a":1}', 1, 1, 1, 'api')`,
	} {
		if _, err := sqlDB.Exec(q); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	for _, q := range []string{
		`UPDATE record_history SET data = '{}' WHERE record_id = 100`,
		`UPDATE record_history SET at = '2020-01-01T00:00:00.000Z' WHERE record_id = 100`,
		`UPDATE record_history SET op = 'delete' WHERE record_id = 100`,
		`UPDATE record_history SET version = version + 10 WHERE record_id = 100`,
		`UPDATE record_history SET via = 'cli' WHERE record_id = 100`,
		`UPDATE record_history SET token = 'x' WHERE record_id = 100`,
		`UPDATE record_history SET system = 'integration:9' WHERE record_id = 100`,
		`UPDATE record_history SET record_id = 102 WHERE record_id = 100`,
		`UPDATE record_history SET actor = 3 WHERE record_id = 100`,
		`UPDATE record_history SET created_by = 3 WHERE record_id = 100`,
		`UPDATE record_history SET publication = 1 WHERE record_id = 100`,
		`UPDATE records SET version = version - 1 WHERE id = 100`,
		`UPDATE records SET collection_id = 900 WHERE id = 100`,
		`UPDATE records SET collection_id = (SELECT id FROM record_collections WHERE app_id = 10) WHERE id = 2000000900`,
	} {
		if _, err := sqlDB.Exec(q); err == nil {
			t.Errorf("%s was taken", q)
		}
	}
	for _, q := range []string{
		`UPDATE record_history SET actor = NULL, created_by = NULL WHERE record_id = 100`,
		`UPDATE records SET version = version + 1 WHERE id = 100`,
		`UPDATE record_history SET data = '{}', actor = 3 WHERE record_id = 2000000900`,
		`UPDATE records SET version = 1 WHERE id = 2000000900`,
		`DELETE FROM record_history WHERE record_id = 101`,
	} {
		if _, err := sqlDB.Exec(q); err != nil {
			t.Errorf("%s: %v", q, err)
		}
	}
}
