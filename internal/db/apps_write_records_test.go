package db

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/recordstore"
)

var rebuilt = []string{
	"app_operations", "app_effects", "app_effect_cards", "app_attachments", "search_records",
	"search_record_queue", "integration_refs", "app_payment_link_latest", "app_message_receipts", "integration_sends",
}

var everyRow = map[string]string{
	"integration_ref_attempts":   `SELECT * FROM integration_ref_attempts`,
	"integration_ref_duplicates": `SELECT * FROM integration_ref_duplicates`,
	"search_record_fts":          `SELECT * FROM search_record_fts`,
	"app_operations":             `SELECT * FROM app_operations`,
	"app_effects":                `SELECT * FROM app_effects`,
	"app_effect_cards":           `SELECT * FROM app_effect_cards`,
	"app_attachments":            `SELECT * FROM app_attachments`,
	"search_records":             `SELECT * FROM search_records`,
	"search_record_queue":        `SELECT * FROM search_record_queue`,
	"integration_refs":           `SELECT * FROM integration_refs`,
	"app_payment_link_latest":    `SELECT * FROM app_payment_link_latest`,
	"app_message_receipts":       `SELECT * FROM app_message_receipts`,
	"integration_sends":          `SELECT * FROM integration_sends`,
}

var (
	sqlComment = regexp.MustCompile(`--[^\n]*`)
	sqlSpace   = regexp.MustCompile(`\s+`)
	sqlGap     = regexp.MustCompile(`\s*([(),])\s*`)
)

func schemaOf(t *testing.T, sqlDB *sql.DB, table string) string {
	t.Helper()
	rows, err := sqlDB.Query(`SELECT type, name, sql FROM sqlite_master WHERE tbl_name = ? AND sql IS NOT NULL ORDER BY type, name`, table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var kind, name, text string
		if err := rows.Scan(&kind, &name, &text); err != nil {
			t.Fatal(err)
		}
		text = sqlComment.ReplaceAllString(text, "")
		text = strings.ReplaceAll(text, `"`, "")
		text = sqlGap.ReplaceAllString(sqlSpace.ReplaceAllString(strings.TrimSpace(text), " "), "$1")
		out = append(out, kind+" "+name+": "+text)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(out, "\n")
}

func TestTheSwitchRebuildsEachTableAsItWasButForItsRecord(t *testing.T) {
	ctx := context.Background()
	before := open(t, t.TempDir()+"/"+FileName)
	if _, err := migrate(ctx, before, upTo(t, 155)); err != nil {
		t.Fatal(err)
	}
	after := open(t, t.TempDir()+"/"+FileName)
	if _, err := Migrate(ctx, after); err != nil {
		t.Fatal(err)
	}
	for _, table := range rebuilt {
		want := strings.ReplaceAll(schemaOf(t, before, table), "REFERENCES app_rows(id)", "REFERENCES records(id)")
		if got := schemaOf(t, after, table); got != want || !strings.Contains(got, "REFERENCES records(id)") {
			t.Errorf("%s:\n%s\nwant\n%s", table, got, want)
		}
	}
	var refs int
	if err := after.QueryRow(`SELECT count(*) FROM sqlite_master m, pragma_foreign_key_list(m.name) f
		WHERE m.type = 'table' AND f."table" IN ('app_rows', 'app_rows_moved') AND m.name <> 'app_row_history_moved'`).Scan(&refs); err != nil || refs != 0 {
		t.Fatalf("%d tables still refer to the apps' old rows, %v", refs, err)
	}
	if err := after.QueryRow(`SELECT count(*) FROM pragma_foreign_key_check`).Scan(&refs); err != nil || refs != 0 {
		t.Fatalf("%d foreign keys point nowhere, %v", refs, err)
	}
}

func switchFixture(t *testing.T) *sql.DB {
	t.Helper()
	sqlDB := moveFixture(t)
	for _, q := range []string{
		`INSERT INTO integrations (id, workspace_id, public_id, provider, name, display_name, mode, max_amount_minor, currencies)
			VALUES (4, 1, '0123456789abcdef0123456789abcdef', 'stripe', 'pay', 'Pay', 'test', 1000, '["EUR"]')`,
		`INSERT INTO app_operations (id, app_id, user_id, operation, action, request_hash, record_id) VALUES
			(30, 10, 1, 'op-one-0001', 'add', 'h', 100), (31, 10, 1, 'op-two-0001', 'add', 'h', NULL)`,
		`INSERT INTO app_effects (id, app_id, operation_id, position, kind, record_id, record_revision, user_id, action_kind, payload, next_attempt_at)
			VALUES (40, 10, 30, 0, 'create_card', 100, 3, 1, 'insert', '{}', '2026-01-01T00:00:00.000Z')`,
		`INSERT INTO app_effect_cards (app_id, record_id, name, space_id, board_id, card_id, made_by) VALUES (10, 100, 'card', 1, 2, 3, 40)`,
		`INSERT INTO app_attachments (id, app_id, space_id, field, owner, status, size, received, content_type, row_id, attached_at, kind)
			VALUES ('0123456789abcdef0123456789abcdef', 10, 1, 'pic', 1, 'ready', 5, 5, 'image/png', 100, '2026-01-02T00:00:00.000Z', 'attachment')`,
		`INSERT INTO search_records (row_id, text_format) VALUES (100, 1)`,
		`INSERT INTO search_record_fts (rowid, body) VALUES (100, 'lunch')`,
		`DELETE FROM search_record_queue WHERE row_id <> 102`,
		`INSERT INTO integration_refs (id, token, integration_id, app_id, record_id, slot, effect_id, amount_minor, currency, state)
			VALUES (50, 'abcdefabcdefabcdefabcdefabcdefab', 4, 10, 100, 'pay', 40, 500, 'EUR', 'open')`,
		`INSERT INTO integration_ref_attempts (ref_id, seq, token) VALUES (50, 0, 'fedcbafedcbafedcbafedcbafedcbafe')`,
		`INSERT INTO integration_ref_duplicates (ref_id, payment_key, amount_minor, currency) VALUES (50, 'key', 500, 'EUR')`,
		`INSERT INTO app_payment_link_latest (app_id, record_id, field, effect_id) VALUES (10, 100, 'link', 40)`,
		`INSERT INTO app_message_receipts (app_id, integration_id, provider_message_id, row_id, channel, reply_to)
			VALUES (10, 4, 'm1', 100, 'email', 'a@example.com')`,
		`INSERT INTO integration_sends (id, integration_id, app_id, record_id, effect_id, state) VALUES (60, 4, 10, 100, 40, 'sending')`,
		`UPDATE sqlite_sequence SET seq = seq + 1000 WHERE name IN ('app_operations', 'app_effects', 'integration_refs', 'integration_sends')`,
	} {
		if _, err := sqlDB.Exec(q); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	return sqlDB
}

func tableRows(t *testing.T, sqlDB *sql.DB, table string) string {
	t.Helper()
	query, ok := everyRow[table]
	if !ok {
		t.Fatalf("no query for %s", table)
	}
	rows, err := sqlDB.Query(query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for rows.Next() {
		values := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprint(values...))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(out, "\n")
}

func TestTheSwitchKeepsEveryRowAndCounterOfTheRebuiltTables(t *testing.T) {
	sqlDB := switchFixture(t)
	tables := append([]string{"integration_ref_attempts", "integration_ref_duplicates", "search_record_fts"}, rebuilt...)
	before := map[string]string{}
	for _, table := range tables {
		before[table] = tableRows(t, sqlDB, table)
	}
	sequences := `SELECT group_concat(name || ':' || seq, ',') FROM (SELECT * FROM sqlite_sequence
		WHERE name IN ('app_operations', 'app_effects', 'integration_refs', 'integration_sends') ORDER BY name)`
	var counters string
	if err := sqlDB.QueryRow(sequences).Scan(&counters); err != nil {
		t.Fatal(err)
	}
	if _, err := Migrate(context.Background(), sqlDB); err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		if got := tableRows(t, sqlDB, table); got != before[table] || got == "" {
			t.Errorf("%s after the switch:\n%s\nwas\n%s", table, got, before[table])
		}
	}
	var now string
	if err := sqlDB.QueryRow(sequences).Scan(&now); err != nil || now != counters {
		t.Fatalf("the counters are %s, were %s (%v)", now, counters, err)
	}
	if _, err := sqlDB.Exec(`DELETE FROM records WHERE id = 100`); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`SELECT count(*) FROM app_operations WHERE record_id = 100`,
		`SELECT count(*) FROM app_effects`,
		`SELECT count(*) FROM app_effect_cards`,
		`SELECT count(*) FROM app_attachments`,
		`SELECT count(*) FROM search_records`,
		`SELECT count(*) FROM search_record_fts`,
		`SELECT count(*) FROM integration_refs`,
		`SELECT count(*) FROM integration_ref_attempts`,
		`SELECT count(*) FROM app_payment_link_latest`,
		`SELECT count(*) FROM app_message_receipts`,
		`SELECT count(*) FROM integration_sends`,
	} {
		var n int
		if err := sqlDB.QueryRow(q).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s = %d after the record went, %v", q, n, err)
		}
	}
}

func TestTheAppsTablesReadAsTheyWereThroughTheirViews(t *testing.T) {
	sqlDB := switchFixture(t)
	if _, err := migrate(context.Background(), sqlDB, upTo(t, 156)); err != nil {
		t.Fatal(err)
	}
	const rows = `SELECT id, app_id, data, created_at, created_by, updated_at, updated_by, revision,
		created_by_agent, nullif(created_via, ''), nullif(created_action, ''), updated_by_agent, nullif(updated_via, ''), nullif(updated_action, ''),
		deleted_at, deleted_by, CASE WHEN deleted_at IS NULL THEN 0 ELSE deleted_by_agent END,
		CASE WHEN deleted_at IS NOT NULL THEN nullif(deleted_via, '') END, CASE WHEN deleted_at IS NOT NULL THEN nullif(deleted_action, '') END,
		updated_system, created_system, updated_agent_effect, created_publication FROM `
	const history = `SELECT id, app_id, row_id, revision, operation, data, at, actor, actor_agent, nullif(actor_via, ''), nullif(action, ''),
		synthetic, actor_system, actor_agent_effect, actor_publication FROM `
	for name, q := range map[string][2]string{
		"app_rows":        {rows + "app_rows", rows + "app_rows_moved"},
		"app_row_history": {history + "app_row_history", history + "app_row_history_moved"},
	} {
		var diff int
		if err := sqlDB.QueryRow(`SELECT count(*) FROM (` + q[0] + ` EXCEPT ` + q[1] + `) UNION ALL SELECT count(*) FROM (` + q[1] + ` EXCEPT ` + q[0] + `)`).Scan(&diff); err != nil {
			t.Fatal(err)
		}
		var view, moved int
		if err := sqlDB.QueryRow(`SELECT (SELECT count(*) FROM (`+q[0]+`)), (SELECT count(*) FROM (`+q[1]+`))`).Scan(&view, &moved); err != nil {
			t.Fatal(err)
		}
		if diff != 0 || view != moved || view == 0 {
			t.Errorf("%s: the view has %d rows, the moved table %d, %d differ", name, view, moved, diff)
		}
	}
	var other int
	if _, err := sqlDB.Exec(`INSERT INTO record_collections (space_id, space_generation, app_id, name, version, declaration)
		SELECT 1, generation, 10, 'extras', 1, '{"fields":{},"scope":"all"}' FROM spaces WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec(`INSERT INTO records (collection_id, data, declared) SELECT id, '{}', 1 FROM record_collections WHERE name = 'extras'`); err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.QueryRow(`SELECT count(*) FROM app_rows WHERE data = '{}'`).Scan(&other); err != nil || other != 0 {
		t.Fatalf("an app's other collection shows in app_rows: %d, %v", other, err)
	}
}

func TestEveryAppHasItsCollectionAndItsRecordsQueueForSearch(t *testing.T) {
	sqlDB := switchFixture(t)
	if _, err := Migrate(context.Background(), sqlDB); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec(`INSERT INTO apps (id, space_id, name, definition, created_by) VALUES (13, 2, 'New', '{}', 3)`); err != nil {
		t.Fatal(err)
	}
	var made string
	if err := sqlDB.QueryRow(`SELECT c.space_id || ' ' || (c.space_generation = (SELECT generation FROM spaces WHERE id = 2)) || ' ' || c.version || ' ' || c.declaration || ' ' || c.created_by || ' ' || h.op
		FROM record_collections c JOIN record_collection_history h ON h.collection_id = c.id
		WHERE c.app_id = 13 AND c.name = 'records'`).Scan(&made); err != nil {
		t.Fatal(err)
	}
	if want := `2 1 1 {"fields":{},"scope":"all"} 3 declare`; made != want {
		t.Fatalf("the new app's collection: %s; want %s", made, want)
	}
	if _, err := sqlDB.Exec(`DELETE FROM search_record_queue`); err != nil {
		t.Fatal(err)
	}
	queued := func() string {
		var ids sql.NullString
		if err := sqlDB.QueryRow(`SELECT group_concat(row_id, ',') FROM (SELECT row_id FROM search_record_queue ORDER BY row_id)`).Scan(&ids); err != nil {
			t.Fatal(err)
		}
		if _, err := sqlDB.Exec(`DELETE FROM search_record_queue`); err != nil {
			t.Fatal(err)
		}
		return ids.String
	}
	for _, step := range []struct{ do, want string }{
		{`INSERT INTO records (id, collection_id, data, declared) SELECT 2000000000, id, '{}', 1 FROM record_collections WHERE app_id = 13`, "2000000000"},
		{`UPDATE records SET data = '{"a":1}' WHERE id = 2000000000`, "2000000000"},
		{`UPDATE records SET deleted_at = '2026-01-01T00:00:00.000Z' WHERE id = 2000000000`, "2000000000"},
		{`UPDATE records SET version = 9 WHERE id = 2000000000`, ""},
		{`UPDATE apps SET live_release = NULL WHERE id = 10`, "100,101,102"},
		{`UPDATE apps SET archived_at = '2026-01-01T00:00:00.000Z' WHERE id = 11`, "200"},
		{`INSERT INTO record_collections (space_id, space_generation, name, version, declaration)
			SELECT 1, generation, 'plain', 1, '{"fields":{},"scope":"all"}' FROM spaces WHERE id = 1`, ""},
		{`INSERT INTO records (collection_id, data, declared) SELECT id, '{}', 1 FROM record_collections WHERE name = 'plain'`, ""},
		{`INSERT INTO record_collections (space_id, space_generation, app_id, name, version, declaration)
			SELECT 2, generation, 13, 'other', 1, '{"fields":{},"scope":"all"}' FROM spaces WHERE id = 2`, ""},
		{`INSERT INTO records (collection_id, data, declared) SELECT id, '{}', 1 FROM record_collections WHERE name = 'other'`, ""},
		{`UPDATE records SET data = '{"b":2}' WHERE collection_id = (SELECT id FROM record_collections WHERE name = 'other')`, ""},
	} {
		if _, err := sqlDB.Exec(step.do); err != nil {
			t.Fatalf("%s: %v", step.do, err)
		}
		if got := queued(); got != step.want {
			t.Errorf("%s queued %q; want %q", step.do, got, step.want)
		}
	}
}

func TestATestsWriteToTheAppsViewsLandsInTheStore(t *testing.T) {
	sqlDB := switchFixture(t)
	if _, err := migrate(context.Background(), sqlDB, upTo(t, 156)); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO app_rows (id, app_id, data, created_by, created_by_agent, created_via, created_action, deleted_at, deleted_by_agent, deleted_via)
			VALUES (300, 11, '{"name":"Bo"}', 3, 1, 'laptop', 'add', '2026-03-01T00:00:00.000Z', 1, 'phone')`,
		`UPDATE app_rows SET data = '{"name":"Bob"}', revision = 2, updated_by = 2, updated_via = 'desk' WHERE id = 300`,
	} {
		if _, err := sqlDB.Exec(q); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	var got string
	if err := sqlDB.QueryRow(`SELECT concat_ws('|', c.app_id, r.data, r.version, r.declared, r.created_by, r.created_via, r.created_token, r.created_action,
		r.updated_by, r.updated_via, r.updated_token, r.deleted_at, r.deleted_via, r.deleted_token)
		FROM records r JOIN record_collections c ON c.id = r.collection_id WHERE r.id = 300`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want := `11|{"name":"Bob"}|2|1|3|agent|laptop|add|2|app|desk|2026-03-01T00:00:00.000Z|agent|phone`; got != want {
		t.Fatalf("the record: %s; want %s", got, want)
	}
	for _, q := range []string{`DELETE FROM app_row_history WHERE row_id = 100 AND revision = 1`, `DELETE FROM app_rows WHERE id = 100`} {
		if _, err := sqlDB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	var left string
	if err := sqlDB.QueryRow(`SELECT (SELECT count(*) FROM records WHERE id = 100) || ' ' || (SELECT count(*) FROM record_history WHERE record_id = 100)
		|| ' ' || (SELECT count(*) FROM app_rows_moved WHERE id = 100)`).Scan(&left); err != nil || left != "0 0 1" {
		t.Fatalf("after deleting through the views: %s, %v", left, err)
	}
	for _, q := range []string{
		`UPDATE app_row_history SET data = '{}' WHERE row_id = 102`,
		`INSERT INTO app_row_history (app_id, row_id, revision, operation, data) VALUES (10, 102, 9, 'update', '{}')`,
		`INSERT INTO app_rows_moved (app_id, data) VALUES (10, '{}')`,
	} {
		if _, err := sqlDB.Exec(q); err == nil {
			t.Errorf("%s was taken", q)
		}
	}
}

var oldTableWrite = regexp.MustCompile(`(?i)\b(INSERT\s+(OR\s+\w+\s+)?INTO|UPDATE|DELETE\s+FROM|FROM|JOIN)\s+` + "[\"`\\[]?" + `app_row(?:s|_history|_ids)` + "(?:[\"`\\]]|\\b)")

func TestTheOldTablesGuardFindsQuotedNames(t *testing.T) {
	for _, q := range []string{
		"SELECT * FROM app_rows",
		`SELECT * FROM "app_rows"`,
		"SELECT * FROM `app_row_history`",
		"INSERT OR IGNORE INTO [app_row_ids] VALUES (1)",
		`UPDATE "app_row_history" SET x = 1`,
		"DELETE FROM `app_rows` WHERE id = 1",
		"SELECT 1 FROM records JOIN [app_rows] ON 1",
	} {
		if !oldTableWrite.MatchString(q) {
			t.Errorf("the guard misses %s", q)
		}
	}
	for _, q := range []string{
		"SELECT * FROM app_rows_moved",
		`SELECT * FROM "app_rows_moved"`,
		"SELECT * FROM app_row_history_moved",
		"SELECT * FROM records",
	} {
		if oldTableWrite.MatchString(q) {
			t.Errorf("the guard flags %s", q)
		}
	}
}

func TestNoServerCodeReadsOrWritesTheAppsOldTables(t *testing.T) {
	skip := map[string]bool{".git": true, ".claude": true, "node_modules": true, "web": true, "agent": true, "testdata": true}
	var found []string
	root, err := os.OpenRoot(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	err = fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skip[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		raw, err := fs.ReadFile(root.FS(), path)
		if err != nil {
			return err
		}
		if m := oldTableWrite.Find(raw); m != nil {
			found = append(found, fmt.Sprintf("%s: %s", path, m))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) > 0 {
		t.Fatalf("server code reads or writes the apps' old tables, which the record store replaced:\n%s", strings.Join(found, "\n"))
	}
}

func TestTheMovedTablesRefuseDeletesAndNewIdsButFollowTheirAppAndSpace(t *testing.T) {
	sqlDB := switchFixture(t)
	if _, err := Migrate(context.Background(), sqlDB); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`DELETE FROM app_rows_moved WHERE id = 101`,
		`DELETE FROM app_row_history_moved WHERE row_id = 102`,
		`UPDATE app_rows_moved SET rowid = 999 WHERE id = 101`,
		`UPDATE app_rows_moved SET id = 999 WHERE id = 101`,
		`UPDATE app_row_history_moved SET rowid = rowid + 1000 WHERE row_id = 102`,
	} {
		if _, err := sqlDB.Exec(q); err == nil {
			t.Errorf("%s was taken", q)
		}
	}
	moved := func() string {
		t.Helper()
		var got string
		if err := sqlDB.QueryRow(`SELECT (SELECT ifnull(group_concat(app_id || ':' || id, ','), '') FROM (SELECT app_id, id FROM app_rows_moved ORDER BY id))
			|| ' ' || (SELECT count(DISTINCT app_id) FROM app_row_history_moved)`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := moved(); got != "10:100,10:101,10:102,11:200 2" {
		t.Fatalf("before: %s", got)
	}
	if _, err := sqlDB.Exec(`DELETE FROM apps WHERE id = 10`); err != nil {
		t.Fatalf("an app's delete: %v", err)
	}
	if got := moved(); got != "11:200 1" {
		t.Fatalf("after the app's delete: %s", got)
	}
	if _, err := sqlDB.Exec(`DELETE FROM spaces WHERE id = 2`); err != nil {
		t.Fatalf("a space's delete: %v", err)
	}
	if got := moved(); got != " 0" {
		t.Fatalf("after the space's delete: %s", got)
	}
}

func TestAMovedRowRefusesItsOwnDeleteAndNewIdWithoutTheOtherFreezes(t *testing.T) {
	sqlDB := switchFixture(t)
	if _, err := Migrate(context.Background(), sqlDB); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec(`DROP TRIGGER app_row_history_moved_delete; DROP TRIGGER app_rows_moved_update`); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`UPDATE app_rows_moved SET rowid = 999 WHERE id = 101`,
		`DELETE FROM app_rows_moved WHERE id = 101`,
	} {
		if _, err := sqlDB.Exec(q); err == nil || !strings.Contains(err.Error(), "moved to the record store") {
			t.Errorf("%s: %v", q, err)
		}
	}
}

func TestTheSweepPurgesAMovedRecordsFrozenCopiesWithIt(t *testing.T) {
	ctx := context.Background()
	sqlDB := switchFixture(t)
	if _, err := Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	left := func() string {
		t.Helper()
		var got string
		if err := sqlDB.QueryRow(`SELECT
			(SELECT ifnull(group_concat(id), '') FROM (SELECT id FROM app_rows_moved ORDER BY id)) || ' ' ||
			(SELECT ifnull(group_concat(DISTINCT row_id), '') FROM (SELECT row_id FROM app_row_history_moved ORDER BY row_id))`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := left(); got != "100,101,102,200 100,101,102,200" {
		t.Fatalf("before the sweep: %s", got)
	}
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	n, err := recordstore.PurgeAppRecords(ctx, tx, []int64{100, 101})
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("purged %d; want the deleted record only", n)
	}
	if got := left(); got != "100,102,200 100,102,200" {
		t.Fatalf("after the sweep: %s", got)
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
