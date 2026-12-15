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
	ctx := context.Background()
	sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := migrate(ctx, sqlDB, upTo(t, 152)); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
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
	} {
		if _, err := sqlDB.ExecContext(ctx, q); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	if _, err := migrate(ctx, sqlDB, upTo(t, 153)); err != nil {
		t.Fatal(err)
	}
	return sqlDB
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
