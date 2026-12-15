package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func storeBeforeTheFloor(t *testing.T) *sql.DB {
	t.Helper()
	sqlDB, err := seededBeforeTheFloor(t)
	if err != nil {
		t.Fatal(err)
	}
	return sqlDB
}

func seededBeforeTheFloor(t *testing.T, extra ...string) (*sql.DB, error) {
	t.Helper()
	ctx := context.Background()
	sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := migrate(ctx, sqlDB, upTo(t, 152)); err != nil {
		t.Fatal(err)
	}
	for _, q := range append([]string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.com', 'A', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (1, 1, 'shared', 'Team')`,
		`INSERT INTO apps (id, space_id, name, definition, created_by) VALUES (10, 1, 'Expenses', '{}', 1)`,
		`INSERT INTO app_rows (id, app_id, data, created_by, updated_by) VALUES (1, 10, '{"title":"Lunch"}', 1, 1), (2, 10, '{"title":"Taxi"}', 1, 1)`,
		`INSERT INTO app_row_history (app_id, row_id, revision, operation, data, actor) VALUES
			(10, 1, 1, 'insert', '{"title":"Lunch"}', 1), (10, 2, 1, 'insert', '{"title":"Taxi"}', 1)`,
		`UPDATE app_row_ids SET high = 7 WHERE id = 1`,
		`INSERT INTO record_collections (id, space_id, space_generation, name, version, declaration)
			SELECT 1, 1, generation, 'people', 2, '{"fields":{"name":{"type":"string"},"friend":{"type":"ref"},"friends":{"type":"list","items":{"type":"ref"}},"tags":{"type":"list","items":{"type":"string"}},"ok":{"type":"boolean"}},"scope":"all","removed":{"old":{"type":"ref"}}}' FROM spaces WHERE id = 1`,
		`INSERT INTO record_collections (id, space_id, space_generation, name, version, declaration)
			SELECT 2, 1, generation, 'plain', 1, '{"fields":{"n":{"type":"integer"}},"scope":"all"}' FROM spaces WHERE id = 1`,
		`INSERT INTO records (id, collection_id, data, declared, created_by, version) VALUES
			(1, 1, '{"name":"Ada","friend":2,"friends":[2,3,99],"tags":["x"],"ok":true,"old":3}', 2, 1, 2),
			(2, 1, '{"name":"Bo","friend":1,"friends":null,"ok":false}', 2, 1, 1),
			(3, 1, '{"name":"Cy","friends":[]}', 2, 1, 1),
			(4, 2, '{"n":2}', 1, 1, 1)`,
		`INSERT INTO record_history (record_id, collection_id, op, data, version, created_by, actor, via) VALUES
			(1, 1, 'create', '{"name":"Ada","friend":3,"old":2}', 1, 1, 1, 'api'),
			(1, 1, 'update', '{"name":"Ada","friend":2,"friends":[2,3,99],"tags":["x"],"ok":true,"old":3}', 2, 1, 1, 'api'),
			(2, 1, 'create', '{"name":"Bo","friend":1,"ok":false}', 1, 1, 1, 'api'),
			(4, 2, 'create', '{"n":2}', 1, 1, 1, 'api')`,
	}, extra...) {
		if _, err := sqlDB.ExecContext(ctx, q); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	_, err := migrate(ctx, sqlDB, upTo(t, 153))
	return sqlDB, err
}

func TestTheStoresEarlierRecordsMoveAboveTheAppsWithTheirHistoryAndRefs(t *testing.T) {
	sqlDB := storeBeforeTheFloor(t)
	const a, b, c, d = 1000000001, 1000000002, 1000000003, 1000000004
	for id, want := range map[int64]string{
		a: `{"name":"Ada","friend":1000000002,"friends":[1000000002,1000000003,99],"tags":["x"],"ok":true,"old":1000000003}`,
		b: `{"name":"Bo","friend":1000000001,"friends":null,"ok":false}`,
		c: `{"name":"Cy","friends":[]}`,
		d: `{"n":2}`,
	} {
		var data string
		if err := sqlDB.QueryRow(`SELECT data FROM records WHERE id = ?`, id).Scan(&data); err != nil {
			t.Fatalf("record %d: %v", id, err)
		}
		if data != want {
			t.Errorf("record %d = %s; want %s", id, data, want)
		}
	}
	var low int
	if err := sqlDB.QueryRow(`SELECT count(*) FROM records WHERE id < 1000000000`).Scan(&low); err != nil || low != 0 {
		t.Fatalf("records left below the floor: %d %v", low, err)
	}
	rows, err := sqlDB.Query(`SELECT record_id || ' ' || data FROM record_history ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var history []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			t.Fatal(err)
		}
		history = append(history, h)
	}
	want := []string{
		`1000000001 {"name":"Ada","friend":1000000003,"old":1000000002}`,
		`1000000001 {"name":"Ada","friend":1000000002,"friends":[1000000002,1000000003,99],"tags":["x"],"ok":true,"old":1000000003}`,
		`1000000002 {"name":"Bo","friend":1000000001,"ok":false}`,
		`1000000004 {"n":2}`,
	}
	if strings.Join(history, "\n") != strings.Join(want, "\n") {
		t.Fatalf("history:\n%s\nwant\n%s", strings.Join(history, "\n"), strings.Join(want, "\n"))
	}
	var bytes, counted int64
	if err := sqlDB.QueryRow(`SELECT sum(stored_bytes), (SELECT sum(length(CAST(data AS BLOB))) FROM records) + (SELECT sum(length(CAST(data AS BLOB))) FROM record_history) FROM record_collections`).Scan(&bytes, &counted); err != nil || bytes != counted {
		t.Fatalf("stored bytes %d, counted %d: %v", bytes, counted, err)
	}
	if got := recordsCounter(t, sqlDB); got != d {
		t.Fatalf("counter %d; want the last renumbered id", got)
	}
	if _, err := migrate(context.Background(), sqlDB, withMove(t)); err != nil {
		t.Fatalf("the move after the renumbering: %v", err)
	}
	var moved int
	if err := sqlDB.QueryRow(`SELECT count(*) FROM records WHERE id IN (1, 2)`).Scan(&moved); err != nil || moved != 2 {
		t.Fatalf("the apps' records 1 and 2 in the store: %d %v", moved, err)
	}
}

func one(t *testing.T, sqlDB *sql.DB, q string, args ...any) string {
	t.Helper()
	var v sql.NullString
	if err := sqlDB.QueryRow(q, args...).Scan(&v); err != nil {
		t.Fatalf("%v\n%s", err, q)
	}
	return v.String
}

func TestARefWrittenAsADecimalNumberIsRenumberedToo(t *testing.T) {
	sqlDB, err := seededBeforeTheFloor(t,
		`UPDATE records SET data = '{"name":"Bo","friend":1e0,"friends":[1.0,3e0],"old":3.0}' WHERE id = 2`,
		`UPDATE record_history SET data = '{"name":"Bo","friend":1.0,"old":1e0}' WHERE record_id = 2`)
	if err != nil {
		t.Fatal(err)
	}
	if got := one(t, sqlDB, `SELECT data FROM records WHERE id = 1000000002`); got != `{"name":"Bo","friend":1000000001,"friends":[1000000001,1000000003],"old":1000000003}` {
		t.Errorf("the record: %s", got)
	}
	if got := one(t, sqlDB, `SELECT data FROM record_history WHERE record_id = 1000000002`); got != `{"name":"Bo","friend":1000000001,"old":1000000001}` {
		t.Errorf("the history: %s", got)
	}
}

func TestARefsDefaultFollowsTheRecordItNames(t *testing.T) {
	const decl = `{"fields":{"name":{"type":"string","default":"1"},"friend":{"type":"ref","default":1},"best":{"type":"ref","default":2.0},"friends":{"type":"list","items":{"type":"ref"},"default":[2,3e0,99]},"n":{"type":"integer","default":1}},"scope":"all","removed":{"old":{"type":"ref","default":3}}}`
	sqlDB, err := seededBeforeTheFloor(t,
		`UPDATE record_collections SET declaration = '`+decl+`' WHERE id = 1`,
		`INSERT INTO record_collection_history (collection_id, version, op, declaration) VALUES (1, 1, 'declare', '`+decl+`'),
			(2, 1, 'declare', '{"fields":{"n":{"type":"integer","default":1}},"scope":"all"}')`)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"fields":{"name":{"type":"string","default":"1"},"friend":{"type":"ref","default":1000000001},"best":{"type":"ref","default":1000000002},"friends":{"type":"list","items":{"type":"ref"},"default":[1000000002,1000000003,99]},"n":{"type":"integer","default":1}},"scope":"all","removed":{"old":{"type":"ref","default":1000000003}}}`
	if got := one(t, sqlDB, `SELECT declaration FROM record_collections WHERE id = 1`); got != want {
		t.Errorf("the declaration:\n%s\nwant\n%s", got, want)
	}
	if got := one(t, sqlDB, `SELECT declaration FROM record_collection_history WHERE collection_id = 1`); got != want {
		t.Errorf("the declaration's history:\n%s\nwant\n%s", got, want)
	}
	if got := one(t, sqlDB, `SELECT declaration FROM record_collection_history WHERE collection_id = 2`); got != `{"fields":{"n":{"type":"integer","default":1}},"scope":"all"}` {
		t.Errorf("a collection without refs: %s", got)
	}
}

const appInsert = `INSERT INTO app_rows (id, app_id, data) VALUES (max(coalesce((SELECT max(id) FROM app_rows), 0), (SELECT high FROM app_row_ids)) + 1, 10, '{}') RETURNING id`

func TestTheStoreAndTheAppsNeverGiveTheSameIdAfterTheRenumbering(t *testing.T) {
	sqlDB, err := seededBeforeTheFloor(t, `UPDATE app_row_ids SET high = 2000000000 WHERE id = 1`)
	if err != nil {
		t.Fatal(err)
	}
	if got := one(t, sqlDB, `SELECT max(id) FROM records`); got != "2000000004" {
		t.Fatalf("the renumbered records end at %s", got)
	}
	var ids []string
	for _, q := range []string{
		appInsert,
		`INSERT INTO records (collection_id, data, declared) VALUES (2, '{"n":1}', 1) RETURNING id`,
		appInsert,
		`INSERT INTO records (collection_id, data, declared) VALUES (2, '{"n":1}', 1) RETURNING id`,
	} {
		ids = append(ids, one(t, sqlDB, q))
	}
	if got := strings.Join(ids, " "); got != "2000000005 2000000006 2000000007 2000000008" {
		t.Fatalf("ids given in turn: %s", got)
	}
	if _, err := migrate(context.Background(), sqlDB, withMove(t)); err != nil {
		t.Fatalf("the move: %v", err)
	}
}

func TestIdsThatWouldPassTheJSONLimitStopTheMigrationAndChangeNothing(t *testing.T) {
	sqlDB, err := seededBeforeTheFloor(t, `UPDATE app_row_ids SET high = 9007199254740988 WHERE id = 1`)
	if err == nil || !strings.Contains(err.Error(), "record_ids_room") {
		t.Fatalf("the migration: %v", err)
	}
	if got := one(t, sqlDB, `SELECT group_concat(id) FROM (SELECT id FROM records ORDER BY id)`); got != "1,2,3,4" {
		t.Fatalf("records after the refusal: %s", got)
	}
	if got := one(t, sqlDB, `SELECT count(*) FROM schema_migrations WHERE name = '0153_record_ids_above_apps.sql'`); got != "0" {
		t.Fatalf("0153 recorded: %s", got)
	}
	if _, err := sqlDB.Exec(`UPDATE app_row_ids SET high = 9007199254740987 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := migrate(context.Background(), sqlDB, upTo(t, 153)); err != nil {
		t.Fatalf("the migration with room for every id: %v", err)
	}
	if got := one(t, sqlDB, `SELECT max(id) FROM records`); got != "9007199254740991" {
		t.Fatalf("the last id: %s", got)
	}
}
