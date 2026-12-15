package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"modernc.org/sqlite"
)

const sqliteLimitLength = 0

const stagedMove = "9000_apps_records_move.sql"

func withMove(t *testing.T) fstest.MapFS {
	t.Helper()
	all := upTo(t, 9999)
	raw, err := os.ReadFile(filepath.Join("staged", "apps_records_move.sql"))
	if err != nil {
		t.Fatal(err)
	}
	all[stagedMove] = &fstest.MapFile{Data: raw}
	return all
}

const moveDraft = `{"collection":{"fields":[{"name":"name","type":"string","max_length":50},{"name":"n","type":"number"}]}}`

const moveLive = `{"collection":{"fields":[
	{"name":"title","type":"string","required":true,"max_length":20},
	{"name":"note","type":"string"},
	{"name":"amount","type":"number","min":0.5,"max":99.5},
	{"name":"done","type":"boolean"},
	{"name":"day","type":"date"},
	{"name":"hour","type":"time"},
	{"name":"kind","type":"choice","options":["a","b"],"option_labels":{"a":"First"}},
	{"name":"photos","type":"attachment","max_files":3},
	{"name":"pic","type":"attachment"},
	{"name":"place","type":"location","capture":"submit"},
	{"name":"signed","type":"signature"},
	{"name":"code","type":"barcode","format":"ean_13"}]}}`

func moveFixture(t *testing.T) *sql.DB {
	t.Helper()
	ctx := context.Background()
	sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES
			(1, 'a@example.com', 'A', 'x'), (2, 'b@example.com', 'B', 'x'), (3, 'c@example.com', 'C', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (1, 1, 'shared', 'Team'), (2, 1, 'shared', 'Sales')`,
		`INSERT INTO publications (id, workspace_id, space_id, space_generation, kind, subject, token_hash, token_hint, title, created_by)
			VALUES (1, 1, 1, 0, 'app_form', 'app:10', 'hash', 'hint', 'Form', 1)`,
		`INSERT INTO apps (id, space_id, name, definition, created_by, created_at, updated_at) VALUES
			(10, 1, 'Expenses', '{"collection":{"fields":[{"name":"old","type":"string"}]}}', 1, '2026-01-01T00:00:00.000Z', '2026-01-05T00:00:00.000Z'),
			(11, 2, 'Leads', '` + moveDraft + `', 3, '2026-02-01T00:00:00.000Z', '2026-02-01T00:00:00.000Z'),
			(12, 1, 'Empty', '{}', NULL, '2026-03-01T00:00:00.000Z', '2026-03-01T00:00:00.000Z')`,
		`INSERT INTO app_releases (app_id, number, definition, definition_version, requires) VALUES (10, 1, '` + moveLive + `', 1, '[]')`,
		`UPDATE apps SET live_release = 1 WHERE id = 10`,
		`INSERT INTO app_rows (id, app_id, data, created_at, created_by, updated_at, updated_by, revision,
			created_by_agent, created_via, created_action, updated_by_agent, updated_via, updated_action, updated_system) VALUES
			(100, 10, '{"title":"Lunch","amount":12}', '2026-01-02T00:00:00.000Z', 1, '2026-01-04T00:00:00.000Z', NULL, 3,
			 1, 'laptop', 'approve', 0, NULL, 'pay', 'integration:7')`,
		`INSERT INTO app_rows (id, app_id, data, created_at, created_by, updated_at, updated_by, revision,
			created_publication, deleted_at, deleted_by, deleted_by_agent, deleted_via, deleted_action) VALUES
			(101, 10, '{"title":"Taxi"}', '2026-01-03T00:00:00.000Z', NULL, '2026-01-06T00:00:00.000Z', 2, 2,
			 1, '2026-01-06T00:00:00.000Z', 2, 1, 'cli token', 'archive')`,
		`INSERT INTO app_rows (id, app_id, data, created_at, created_by, updated_at, updated_by, revision, updated_by_agent, updated_via, updated_agent_effect) VALUES
			(102, 10, '{"title":"Hotel"}', '2026-01-03T00:00:00.000Z', 2, '2026-01-07T00:00:00.000Z', NULL, 4, 0, '', 5)`,
		`INSERT INTO app_rows (id, app_id, data, created_at, created_by, updated_at, updated_by) VALUES
			(200, 11, '{"name":"Ada"}', '2026-02-02T00:00:00.000Z', 3, '2026-02-02T00:00:00.000Z', 3)`,
		`UPDATE app_row_ids SET high = 500 WHERE id = 1`,
		`INSERT INTO app_row_history (id, app_id, row_id, revision, operation, data, at, actor, actor_agent, actor_via, action, synthetic,
			actor_system, actor_agent_effect, actor_publication) VALUES
			(1, 10, 100, 1, 'insert', '{"title":"Lunch"}', '2026-01-02T00:00:00.000Z', 1, 1, 'laptop', 'approve', 0, NULL, NULL, NULL),
			(2, 10, 101, 1, 'insert', '{"title":"Taxi"}', '2026-01-03T00:00:00.000Z', NULL, 0, NULL, NULL, 1, NULL, NULL, 1),
			(3, 10, 100, 2, 'update', '{"title":"Lunch","amount":10}', '2026-01-03T00:00:00.000Z', 2, 0, NULL, NULL, 0, NULL, NULL, NULL),
			(4, 10, 100, 3, 'update', '{"title":"Lunch","amount":12}', '2026-01-04T00:00:00.000Z', NULL, 0, NULL, 'pay', 0, 'integration:7', NULL, NULL),
			(5, 10, 101, 2, 'delete', '{"title":"Taxi"}', '2026-01-06T00:00:00.000Z', 2, 1, 'cli token', 'archive', 0, NULL, NULL, NULL),
			(6, 10, 102, 1, 'insert', '{"title":"Hotel"}', '2026-01-03T00:00:00.000Z', 2, 0, '', NULL, 0, NULL, NULL, NULL),
			(7, 10, 102, 2, 'delete', '{"title":"Hotel"}', '2026-01-04T00:00:00.000Z', 2, 0, NULL, NULL, 0, NULL, NULL, NULL),
			(8, 10, 102, 3, 'restore', '{"title":"Hotel"}', '2026-01-05T00:00:00.000Z', 2, 0, NULL, NULL, 0, NULL, NULL, NULL),
			(9, 10, 102, 4, 'update', '{"title":"Hotel"}', '2026-01-07T00:00:00.000Z', NULL, 0, NULL, NULL, 0, NULL, 5, NULL),
			(10, 11, 200, 1, 'insert', '{"name":"Ada"}', '2026-02-02T00:00:00.000Z', 3, 0, NULL, NULL, 0, NULL, NULL, NULL)`,
	} {
		if _, err := sqlDB.ExecContext(ctx, q); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	return sqlDB
}

func moved(t *testing.T, sqlDB *sql.DB) {
	t.Helper()
	if _, err := migrate(context.Background(), sqlDB, withMove(t)); err != nil {
		t.Fatal(err)
	}
}

func asJSON(t *testing.T, raw string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestTheMoveGivesEachAppACollectionOfItsLiveDeclaration(t *testing.T) {
	sqlDB := moveFixture(t)
	moved(t, sqlDB)
	want := map[int64]string{
		10: `{"scope":"all","fields":{
			"title":{"type":"string","required":true,"max":20},"note":{"type":"string","max":1000},
			"amount":{"type":"number","min":0.5,"max":99.5},"done":{"type":"boolean"},"day":{"type":"date"},
			"hour":{"type":"time"},"kind":{"type":"string","options":["a","b"]},
			"photos":{"type":"attachment","max":3},"pic":{"type":"attachment","max":1},
			"place":{"type":"location"},"signed":{"type":"signature"},"code":{"type":"string","max":1000}}}`,
		11: `{"scope":"all","fields":{"name":{"type":"string","max":50},"n":{"type":"number"}}}`,
		12: `{"scope":"all","fields":{}}`,
	}
	rows, err := sqlDB.Query(`SELECT c.app_id, c.space_id, c.space_generation = s.generation, c.name, c.version, c.declaration,
		coalesce(c.created_by, 0), c.created_at, c.updated_at,
		(SELECT count(*) FROM record_collection_history h WHERE h.collection_id = c.id AND h.op = 'declare' AND h.declaration = c.declaration)
		FROM record_collections c JOIN spaces s ON s.id = c.space_id ORDER BY c.app_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := 0
	for rows.Next() {
		var app, space, by, declared int64
		var sameGen bool
		var name, declaration, created, updated string
		var version int
		if err := rows.Scan(&app, &space, &sameGen, &name, &version, &declaration, &by, &created, &updated, &declared); err != nil {
			t.Fatal(err)
		}
		seen++
		if !reflect.DeepEqual(asJSON(t, declaration), asJSON(t, want[app])) {
			t.Errorf("app %d declares %s; want %s", app, declaration, want[app])
		}
		if !sameGen || name != "records" || version != 1 || declared != 1 {
			t.Errorf("app %d: generation kept %v, name %q, version %d, declared %d", app, sameGen, name, version, declared)
		}
		if app == 11 && (space != 2 || by != 3 || created != "2026-02-01T00:00:00.000Z") {
			t.Errorf("app 11: space %d, by %d, at %s", space, by, created)
		}
	}
	if seen != 3 {
		t.Fatalf("%d collections; want one per app", seen)
	}
}

func TestTheMoveKeepsEachRecordsIdVersionAndAttribution(t *testing.T) {
	sqlDB := moveFixture(t)
	moved(t, sqlDB)
	rows, err := sqlDB.Query(`SELECT x.id, c.app_id, x.data, x.declared, x.version,
		coalesce(x.created_by, 0), x.created_at, coalesce(x.updated_by, 0), x.updated_at, coalesce(x.deleted_by, 0), coalesce(x.deleted_at, ''),
		coalesce(x.created_via, ''), coalesce(x.created_token, ''), coalesce(x.created_action, ''), coalesce(x.created_system, ''), coalesce(x.created_publication, 0),
		coalesce(x.updated_via, ''), coalesce(x.updated_token, ''), coalesce(x.updated_action, ''), coalesce(x.updated_system, ''), coalesce(x.updated_effect, 0),
		coalesce(x.deleted_via, ''), coalesce(x.deleted_token, ''), coalesce(x.deleted_action, ''), coalesce(x.client_key, '')
		FROM records x JOIN record_collections c ON c.id = x.collection_id ORDER BY x.id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		cols := make([]any, 25)
		ptrs := make([]any, len(cols))
		for i := range cols {
			ptrs[i] = &cols[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		parts := make([]string, len(cols))
		for i, c := range cols {
			parts[i] = toText(c)
		}
		got = append(got, strings.Join(parts, "|"))
	}
	want := []string{
		`100|10|{"title":"Lunch","amount":12}|1|3|1|2026-01-02T00:00:00.000Z|0|2026-01-04T00:00:00.000Z|0||agent|laptop|approve||0|app||pay|integration:7|0||||`,
		`101|10|{"title":"Taxi"}|1|2|0|2026-01-03T00:00:00.000Z|2|2026-01-06T00:00:00.000Z|2|2026-01-06T00:00:00.000Z|app||||1|app||||0|agent|cli token|archive|`,
		`102|10|{"title":"Hotel"}|1|4|2|2026-01-03T00:00:00.000Z|0|2026-01-07T00:00:00.000Z|0||app||||0|app||||5||||`,
		`200|11|{"name":"Ada"}|1|1|3|2026-02-02T00:00:00.000Z|3|2026-02-02T00:00:00.000Z|0||app||||0|app||||0||||`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("records:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func toText(v any) string {
	if b, ok := v.([]byte); ok {
		return string(b)
	}
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

func TestTheMoveKeepsEveryHistoryEntryInOrder(t *testing.T) {
	sqlDB := moveFixture(t)
	moved(t, sqlDB)
	rows, err := sqlDB.Query(`SELECT h.record_id, h.version, h.op, h.data, h.at, coalesce(h.created_by, 0), coalesce(h.actor, 0), h.via,
		coalesce(h.token, ''), coalesce(h.action, ''), coalesce(h.system, ''), coalesce(h.effect, 0), coalesce(h.publication, 0), h.synthetic
		FROM record_history h ORDER BY h.id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		cols := make([]any, 14)
		ptrs := make([]any, len(cols))
		for i := range cols {
			ptrs[i] = &cols[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		parts := make([]string, len(cols))
		for i, c := range cols {
			parts[i] = toText(c)
		}
		got = append(got, strings.Join(parts, "|"))
	}
	want := []string{
		`100|1|create|{"title":"Lunch"}|2026-01-02T00:00:00.000Z|1|1|agent|laptop|approve||0|0|0`,
		`101|1|create|{"title":"Taxi"}|2026-01-03T00:00:00.000Z|0|0|app||||0|1|1`,
		`100|2|update|{"title":"Lunch","amount":10}|2026-01-03T00:00:00.000Z|1|2|app||||0|0|0`,
		`100|3|update|{"title":"Lunch","amount":12}|2026-01-04T00:00:00.000Z|1|0|app||pay|integration:7|0|0|0`,
		`101|2|delete|{"title":"Taxi"}|2026-01-06T00:00:00.000Z|0|2|agent|cli token|archive||0|0|0`,
		`102|1|create|{"title":"Hotel"}|2026-01-03T00:00:00.000Z|2|2|app||||0|0|0`,
		`102|2|delete|{"title":"Hotel"}|2026-01-04T00:00:00.000Z|2|2|app||||0|0|0`,
		`102|3|restore|{"title":"Hotel"}|2026-01-05T00:00:00.000Z|2|2|app||||0|0|0`,
		`102|4|update|{"title":"Hotel"}|2026-01-07T00:00:00.000Z|2|0|app||||5|0|0`,
		`200|1|create|{"name":"Ada"}|2026-02-02T00:00:00.000Z|3|3|app||||0|0|0`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("history:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	var bytesKept int
	if err := sqlDB.QueryRow(`SELECT count(*) FROM record_collections c WHERE c.app_id IS NOT NULL AND c.stored_bytes =
		coalesce((SELECT sum(length(data)) FROM records WHERE collection_id = c.id), 0) +
		coalesce((SELECT sum(length(data)) FROM record_history WHERE collection_id = c.id), 0)`).Scan(&bytesKept); err != nil || bytesKept != 3 {
		t.Fatalf("collections whose stored bytes are kept: %d, %v", bytesKept, err)
	}
}

func recordsCounter(t *testing.T, sqlDB *sql.DB) int64 {
	t.Helper()
	var seq int64
	if err := sqlDB.QueryRow(`SELECT seq FROM sqlite_sequence WHERE name = 'records'`).Scan(&seq); err != nil {
		t.Fatal(err)
	}
	return seq
}

func TestTheStoresIdsStartAboveEveryIdTheAppsGaveOrReserved(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		high, row int64
		want      int64
	}{{high: 0, row: 0, want: 1000000000}, {high: 7, row: 5, want: 1000000000}, {high: 2000000000, row: 5, want: 2000000000}, {high: 3, row: 3000000000, want: 3000000000}} {
		sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
		if _, err := migrate(ctx, sqlDB, upTo(t, 152)); err != nil {
			t.Fatal(err)
		}
		for _, q := range []string{
			`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
			`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (1, 1, 'shared', 'Team')`,
			`INSERT INTO apps (id, space_id, name, definition) VALUES (1, 1, 'A', '{}')`,
		} {
			if _, err := sqlDB.ExecContext(ctx, q); err != nil {
				t.Fatal(err)
			}
		}
		if tc.row > 0 {
			if _, err := sqlDB.ExecContext(ctx, `INSERT INTO app_rows (id, app_id, data) VALUES (?, 1, '{}')`, tc.row); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := sqlDB.ExecContext(ctx, `UPDATE app_row_ids SET high = ? WHERE id = 1`, tc.high); err != nil {
			t.Fatal(err)
		}
		if _, err := Migrate(ctx, sqlDB); err != nil {
			t.Fatal(err)
		}
		if got := recordsCounter(t, sqlDB); got != tc.want {
			t.Errorf("high %d, row %d: the store's counter is %d; want %d", tc.high, tc.row, got, tc.want)
		}
	}
}

func TestTheMoveLeavesTheStoresCounterAboveTheAppsReservedIds(t *testing.T) {
	sqlDB := moveFixture(t)
	if _, err := sqlDB.Exec(`UPDATE app_row_ids SET high = 1500000000 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	moved(t, sqlDB)
	if got := recordsCounter(t, sqlDB); got != 1500000000 {
		t.Fatalf("counter %d; want the apps' high-water mark", got)
	}
}

func TestAfterTheMoveTheAppsTablesRefuseEveryWriteButTheirForeignKeys(t *testing.T) {
	sqlDB := moveFixture(t)
	moved(t, sqlDB)
	for _, q := range []string{
		`INSERT INTO app_rows (id, app_id, data) VALUES (300, 10, '{}')`,
		`UPDATE app_rows SET data = '{"title":"x"}' WHERE id = 100`,
		`UPDATE app_rows SET revision = 9 WHERE id = 100`,
		`UPDATE app_rows SET deleted_at = '2026-05-01T00:00:00.000Z' WHERE id = 100`,
		`UPDATE app_rows SET created_by = 2 WHERE id = 100`,
		`UPDATE app_rows SET updated_by = 1 WHERE id = 100`,
		`UPDATE app_rows SET deleted_by = 1 WHERE id = 102`,
		`UPDATE app_rows SET created_publication = 1 WHERE id = 100`,
		`INSERT INTO app_row_history (app_id, row_id, revision, operation, data) VALUES (10, 100, 4, 'update', '{}')`,
		`DELETE FROM app_rows WHERE id = 100`,
		`UPDATE app_rows SET rowid = 300 WHERE id = 100`,
		`DELETE FROM app_row_history WHERE id = 1`,
		`UPDATE app_row_history SET rowid = 300 WHERE id = 1`,
	} {
		if _, err := sqlDB.Exec(q); err == nil || !strings.Contains(err.Error(), "moved to the record store") {
			t.Errorf("%s: %v", q, err)
		}
	}
	for _, q := range []string{
		`UPDATE app_row_history SET data = '{}' WHERE id = 1`,
		`UPDATE app_row_history SET at = '2020-01-01T00:00:00.000Z' WHERE id = 1`,
		`UPDATE app_row_history SET revision = 9 WHERE id = 1`,
		`UPDATE app_row_history SET operation = 'delete' WHERE id = 1`,
		`UPDATE app_row_history SET actor_via = 'x' WHERE id = 1`,
		`UPDATE app_row_history SET actor = 3 WHERE id = 1`,
		`UPDATE app_row_history SET actor_publication = 1 WHERE id = 1`,
	} {
		if _, err := sqlDB.Exec(q); err == nil || !strings.Contains(err.Error(), "never rewritten") {
			t.Errorf("%s: %v", q, err)
		}
	}
	for _, q := range []string{
		`UPDATE app_rows SET created_by = NULL, updated_by = NULL, deleted_by = NULL, created_publication = NULL WHERE id = 102`,
		`UPDATE app_row_history SET actor = NULL WHERE row_id = 102`,
		`DELETE FROM publications WHERE id = 1`,
		`DELETE FROM users WHERE id = 2`,
		`DELETE FROM apps WHERE id = 11`,
	} {
		if _, err := sqlDB.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	var left, people int
	if err := sqlDB.QueryRow(`SELECT count(*), count(created_by) + count(updated_by) + count(deleted_by) + count(created_publication) FROM app_rows`).Scan(&left, &people); err != nil {
		t.Fatal(err)
	}
	if left != 3 || people != 1 {
		t.Fatalf("%d rows with %d people or publications left; want 3 rows and user 1 only", left, people)
	}
	if _, err := sqlDB.Exec(`DROP TRIGGER app_row_history_moved_delete`); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec(`DELETE FROM app_rows WHERE id = 100`); err == nil || !strings.Contains(err.Error(), "moved to the record store") {
		t.Fatalf("a row's own delete: %v", err)
	}
}

func TestAFailedCheckLeavesEverythingAsItWas(t *testing.T) {
	for name, tc := range map[string]struct{ corrupt, check string }{
		"a record id is taken": {`INSERT INTO record_collections (id, space_id, space_generation, name, version, declaration)
			SELECT 1, 1, generation, 'bills', 1, '{"fields":{},"scope":"all"}' FROM spaces WHERE id = 1;
			INSERT INTO records (id, collection_id, data, declared) VALUES (101, 1, '{}', 1)`, "ids_taken"},
		"an app already has a collection": {`INSERT INTO record_collections (space_id, space_generation, app_id, name, version, declaration)
			SELECT 1, generation, 12, 'records', 1, '{"fields":{},"scope":"all"}' FROM spaces WHERE id = 1`, "collections_already_made"},
		"a record changed on the way": {`CREATE TRIGGER corrupt AFTER INSERT ON records WHEN NEW.id = 102
			BEGIN UPDATE records SET data = '{"title":"Motel"}' WHERE id = NEW.id; END`, "record_checksum"},
		"a record went missing": {`CREATE TRIGGER corrupt AFTER INSERT ON records WHEN NEW.id = 200
			BEGIN DELETE FROM records WHERE id = NEW.id; END`, "record_count"},
		"a history entry changed": {`CREATE TRIGGER corrupt AFTER INSERT ON record_history WHEN NEW.version = 3
			BEGIN UPDATE record_history SET op = 'update' WHERE id = NEW.id; END`, "history_checksum"},
		"a history entry went missing": {`CREATE TRIGGER corrupt AFTER INSERT ON record_history WHEN NEW.record_id = 200
			BEGIN DELETE FROM record_history WHERE id = NEW.id; END`, "history_count"},
		"the stored bytes are off": {`CREATE TRIGGER corrupt AFTER INSERT ON records WHEN NEW.id = 100
			BEGIN UPDATE record_collections SET stored_bytes = stored_bytes + 1 WHERE id = NEW.collection_id; END`, "stored_bytes"},
		"a deletion's time changed on the way": {`CREATE TRIGGER corrupt AFTER INSERT ON records WHEN NEW.id = 101
			BEGIN UPDATE records SET deleted_at = '2026-01-09T00:00:00.000Z' WHERE id = NEW.id; END`, "record_checksum"},
		"a record's attribution changed on the way": {`CREATE TRIGGER corrupt AFTER INSERT ON records WHEN NEW.id = 100
			BEGIN UPDATE records SET created_token = 'phone' WHERE id = NEW.id; END`, "record_checksum"},
		"a record's system writer changed on the way": {`CREATE TRIGGER corrupt AFTER INSERT ON records WHEN NEW.id = 100
			BEGIN UPDATE records SET updated_system = NULL WHERE id = NEW.id; END`, "record_checksum"},
		"a history entry's time changed": {`CREATE TRIGGER corrupt AFTER INSERT ON record_history WHEN NEW.record_id = 100 AND NEW.version = 2
			BEGIN UPDATE record_history SET at = '2026-01-09T00:00:00.000Z' WHERE id = NEW.id; END`, "history_checksum"},
		"a history entry's attribution changed": {`CREATE TRIGGER corrupt AFTER INSERT ON record_history WHEN NEW.record_id = 101 AND NEW.version = 2
			BEGIN UPDATE record_history SET token = NULL WHERE id = NEW.id; END`, "history_checksum"},
		"a history entry's publication changed": {`CREATE TRIGGER corrupt AFTER INSERT ON record_history WHEN NEW.record_id = 101 AND NEW.version = 1
			BEGIN UPDATE record_history SET publication = NULL WHERE id = NEW.id; END`, "history_checksum"},
		"an app lost its collection": {`CREATE TRIGGER corrupt AFTER INSERT ON record_collections WHEN NEW.app_id = 12
			BEGIN DELETE FROM record_collections WHERE id = NEW.id; END`, "one_collection_per_app"},
	} {
		t.Run(name, func(t *testing.T) {
			sqlDB := moveFixture(t)
			if _, err := sqlDB.Exec(tc.corrupt); err != nil {
				t.Fatal(err)
			}
			before := snapshot(t, sqlDB)
			_, err := migrate(context.Background(), sqlDB, withMove(t))
			if err == nil || !strings.Contains(err.Error(), "CHECK constraint failed: "+tc.check) {
				t.Fatalf("the move ended with %v; want the check %s to refuse it", err, tc.check)
			}
			if after := snapshot(t, sqlDB); after != before {
				t.Fatalf("the failed move changed the database:\n%s\nbefore\n%s", after, before)
			}
			if _, err := sqlDB.Exec(`UPDATE app_rows SET data = '{"title":"Still writable"}' WHERE id = 100`); err != nil {
				t.Fatalf("app_rows refuses writes after a failed move: %v", err)
			}
			if _, err := sqlDB.Exec(`DROP TRIGGER IF EXISTS corrupt`); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func snapshot(t *testing.T, sqlDB *sql.DB) string {
	t.Helper()
	var out strings.Builder
	for _, q := range []string{
		`SELECT count(*) || ':' || coalesce(sum(length(declaration)), 0) || ':' || coalesce(sum(stored_bytes), 0) FROM record_collections`,
		`SELECT count(*) FROM record_collection_history`,
		`SELECT count(*) || ':' || coalesce(group_concat(id || data), '') FROM records`,
		`SELECT count(*) FROM record_history`,
		`SELECT seq FROM sqlite_sequence WHERE name = 'records'`,
		`SELECT count(*) FROM sqlite_master WHERE name LIKE 'app_row%moved%'`,
		`SELECT count(*) FROM schema_migrations WHERE name = '` + stagedMove + `'`,
		`SELECT count(*) || ':' || group_concat(id || data || revision) FROM app_rows`,
		`SELECT count(*) FROM app_row_history`,
	} {
		var v string
		if err := sqlDB.QueryRow(q).Scan(&v); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		out.WriteString(v + "\n")
	}
	return out.String()
}

func TestTheMoveLeavesAnAppsOtherCollectionsAsTheyAre(t *testing.T) {
	sqlDB := moveFixture(t)
	for _, q := range []string{
		`INSERT INTO record_collections (id, space_id, space_generation, app_id, name, version, declaration)
			SELECT 50, 1, generation, 10, 'extras', 3, '{"fields":{"note":{"type":"string"}},"scope":"own"}' FROM spaces WHERE id = 1`,
		`INSERT INTO records (id, collection_id, data, declared, created_by) VALUES (1000000007, 50, '{"note":"kept"}', 3, 1)`,
		`INSERT INTO record_history (record_id, collection_id, op, data, version, created_by, actor, via)
			VALUES (1000000007, 50, 'create', '{"note":"kept"}', 1, 1, 1, 'api')`,
	} {
		if _, err := sqlDB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	before := snapshotOf(t, sqlDB, 50)
	moved(t, sqlDB)
	if after := snapshotOf(t, sqlDB, 50); after != before {
		t.Fatalf("the move changed another collection of the app:\n%s\nwas\n%s", after, before)
	}
	var n int
	if err := sqlDB.QueryRow(`SELECT count(*) FROM records r JOIN record_collections c ON c.id = r.collection_id
		WHERE c.app_id = 10 AND c.name = 'records'`).Scan(&n); err != nil || n != 3 {
		t.Fatalf("the app's own collection has %d records, %v", n, err)
	}
}

func snapshotOf(t *testing.T, sqlDB *sql.DB, collection int64) string {
	t.Helper()
	var v string
	if err := sqlDB.QueryRow(`SELECT c.version || c.declaration || c.stored_bytes
		|| (SELECT group_concat(id || data) FROM records WHERE collection_id = c.id)
		|| (SELECT count(*) FROM record_history WHERE collection_id = c.id)
		|| (SELECT count(*) FROM record_collection_history WHERE collection_id = c.id)
		FROM record_collections c WHERE c.id = ?`, collection).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestTheChecksNeverBuildAStringOfAnAppsWholeHistory(t *testing.T) {
	ctx := context.Background()
	sqlDB := moveFixture(t)
	note := strings.Repeat("x", 400)
	for rev := 4; rev < 204; rev++ {
		if _, err := sqlDB.Exec(`INSERT INTO app_row_history (app_id, row_id, revision, operation, data, at, actor) VALUES (10, 102, ?, 'update', json_object('title', 'Hotel', 'note', ?), '2026-01-08T00:00:00.000Z', 2)`,
			rev+1, note); err != nil {
			t.Fatal(err)
		}
	}
	sqlDB.SetMaxOpenConns(1)
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sqlite.Limit(conn, sqliteLimitLength, 40000); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	moved(t, sqlDB)
	var n int
	if err := sqlDB.QueryRow(`SELECT count(*) FROM record_history WHERE record_id = 102`).Scan(&n); err != nil || n != 204 {
		t.Fatalf("history of 102 in the store: %d %v", n, err)
	}
}

func TestAPurgedAccountIsADeletedUserOnTheMovedRecordsAndTheirCopies(t *testing.T) {
	sqlDB := moveFixture(t)
	moved(t, sqlDB)
	credited := func() string {
		t.Helper()
		var got string
		if err := sqlDB.QueryRow(`SELECT
			(SELECT count(*) FROM records WHERE 1 IN (created_by, updated_by, deleted_by)) || ' ' ||
			(SELECT count(*) FROM record_history WHERE 1 IN (created_by, actor)) || ' ' ||
			(SELECT count(*) FROM app_rows WHERE 1 IN (created_by, updated_by, deleted_by)) || ' ' ||
			(SELECT count(*) FROM app_row_history WHERE actor = 1) || ' ' ||
			(SELECT count(*) FROM records) || ' ' || (SELECT count(*) FROM record_history)`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	before := strings.Fields(credited())
	for i := range 4 {
		if before[i] == "0" {
			t.Fatalf("the fixture credits user 1 nowhere in part %d: %v", i, before)
		}
	}
	if _, err := sqlDB.Exec(`DELETE FROM users WHERE id = 1`); err != nil {
		t.Fatalf("the purge's delete of the account: %v", err)
	}
	if got := credited(); got != "0 0 0 0 "+before[4]+" "+before[5] {
		t.Fatalf("after the purge: %s; before %v", got, before)
	}
}
