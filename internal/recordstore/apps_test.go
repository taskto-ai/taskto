package recordstore

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
)

func (w *world) appCollection(app int64, declaration string) int64 {
	w.exec(`DELETE FROM record_collections WHERE app_id = ? AND name = 'records'`, app)
	return w.scalar(`INSERT INTO record_collections (space_id, space_generation, app_id, name, version, declaration)
		SELECT a.space_id, s.generation, a.id, 'records', 1, ? FROM apps a JOIN spaces s ON s.id = a.space_id WHERE a.id = ?
		RETURNING id`, declaration, app)
}

func (w *world) appWrite(app int64, reserve func(int) error, fn func(a AppRecords) error) error {
	w.t.Helper()
	ctx := context.Background()
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	a, err := OpenApp(ctx, tx, app, reserve)
	if err == nil {
		err = fn(a)
	}
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func (w *world) row(q string, args ...any) string {
	w.t.Helper()
	var v sql.NullString
	if err := w.db.QueryRow(q, args...).Scan(&v); err != nil {
		w.t.Fatal(err)
	}
	return v.String
}

const emptyApp = `{"fields":{},"scope":"all"}`

func TestAnAppsWritesKeepTheirTimesAttributionAndHistory(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.appCollection(w.openApp, emptyApp)
	var id int64
	if err := w.appWrite(w.openApp, nil, func(a AppRecords) (err error) {
		id, err = a.Create(ctx, `{"title":"a"}`, AppWrite{At: "2026-12-01T10:00:00.000Z", By: w.alice, Agent: true, Token: "laptop", Action: "add"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	steps := []struct {
		op string
		fn func(a AppRecords) error
	}{
		{"update", func(a AppRecords) error {
			return a.Update(ctx, id, 2, `{"title":"b"}`, AppWrite{At: "2026-12-01T11:00:00.000Z", Integration: 7, Action: "paid"})
		}},
		{"update", func(a AppRecords) error {
			return a.Update(ctx, id, 3, `{"title":"c"}`, AppWrite{At: "2026-12-01T12:00:00.000Z", Effect: 9})
		}},
		{"delete", func(a AppRecords) error {
			return a.Delete(ctx, id, 4, AppWrite{At: "2026-12-01T13:00:00.000Z", By: w.carol, Token: "phone", Action: "drop"})
		}},
		{"restore", func(a AppRecords) error {
			return a.Restore(ctx, id, 5, AppWrite{At: "2026-12-01T14:00:00.000Z", By: w.bob})
		}},
	}
	for _, s := range steps {
		if err := w.appWrite(w.openApp, nil, s.fn); err != nil {
			t.Fatalf("%s: %v", s.op, err)
		}
	}
	got := w.row(`SELECT concat_ws('|', data, version, declared, created_at, created_by, created_via, created_token, created_action,
		updated_at, updated_by, updated_via, updated_token, updated_action, updated_system, updated_effect,
		deleted_at, deleted_by, deleted_via, deleted_token, deleted_action) FROM records WHERE id = ?`, id)
	want := strings.Join([]string{`{"title":"c"}`, "5", "1", "2026-12-01T10:00:00.000Z", itoa(w.alice), "agent", "laptop", "add",
		"2026-12-01T14:00:00.000Z", itoa(w.bob), "app"}, "|")
	if got != want {
		t.Fatalf("the record:\n%s\nwant\n%s", got, want)
	}
	history := w.row(`SELECT group_concat(concat_ws(',', op, version, at, actor, via, token, action, system, effect, created_by, data), char(10))
		FROM (SELECT * FROM record_history WHERE record_id = ? ORDER BY id)`, id)
	wantHistory := strings.Join([]string{
		`create,1,2026-12-01T10:00:00.000Z,` + itoa(w.alice) + `,agent,laptop,add,` + itoa(w.alice) + `,{"title":"a"}`,
		`update,2,2026-12-01T11:00:00.000Z,app,paid,integration:7,` + itoa(w.alice) + `,{"title":"b"}`,
		`update,3,2026-12-01T12:00:00.000Z,app,9,` + itoa(w.alice) + `,{"title":"c"}`,
		`delete,4,2026-12-01T13:00:00.000Z,` + itoa(w.carol) + `,app,phone,drop,` + itoa(w.alice) + `,{"title":"c"}`,
		`restore,5,2026-12-01T14:00:00.000Z,` + itoa(w.bob) + `,app,` + itoa(w.alice) + `,{"title":"c"}`,
	}, "\n")
	if history != wantHistory {
		t.Fatalf("the history:\n%s\nwant\n%s", history, wantHistory)
	}
}

func TestAnAppsSystemCreateKeepsItsSource(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.appCollection(w.openApp, emptyApp)
	var id int64
	if err := w.appWrite(w.openApp, nil, func(a AppRecords) (err error) {
		id, err = a.Create(ctx, `{"title":"a"}`, AppWrite{At: "2026-12-01T10:00:00.000Z", Integration: 3, Action: "sale"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got := w.row(`SELECT concat_ws('|', created_by, created_system, created_action, updated_system, updated_by) FROM records WHERE id = ?`, id); got != "integration:3|sale|integration:3" {
		t.Fatalf("the record's source: %s", got)
	}
	if got := w.row(`SELECT concat_ws('|', actor, system, via) FROM record_history WHERE record_id = ?`, id); got != "integration:3|app" {
		t.Fatalf("the history's source: %s", got)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestAnAppsWriteFollowsTheVersionItWasGiven(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.appCollection(w.openApp, emptyApp)
	w.appCollection(w.rolesApp, emptyApp)
	var id int64
	if err := w.appWrite(w.openApp, nil, func(a AppRecords) (err error) {
		id, err = a.Create(ctx, `{"title":"a"}`, AppWrite{By: w.alice})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	before := w.scalar(`SELECT count(*) FROM record_history`)
	for name, c := range map[string]struct {
		app int64
		fn  func(a AppRecords) error
	}{
		"an update that skips a version":   {w.openApp, func(a AppRecords) error { return a.Update(ctx, id, 3, `{}`, AppWrite{By: w.alice}) }},
		"an update that repeats a version": {w.openApp, func(a AppRecords) error { return a.Update(ctx, id, 1, `{}`, AppWrite{By: w.alice}) }},
		"an update through another app":    {w.rolesApp, func(a AppRecords) error { return a.Update(ctx, id, 2, `{}`, AppWrite{By: w.alice}) }},
		"a delete through another app":     {w.rolesApp, func(a AppRecords) error { return a.Delete(ctx, id, 2, AppWrite{By: w.alice}) }},
		"a restore of a live record":       {w.openApp, func(a AppRecords) error { return a.Restore(ctx, id, 2, AppWrite{By: w.alice}) }},
	} {
		if err := w.appWrite(c.app, nil, c.fn); !errors.Is(err, ErrRecordNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := w.appWrite(w.openApp, nil, func(a AppRecords) error { return a.Delete(ctx, id, 2, AppWrite{By: w.alice}) }); err != nil {
		t.Fatal(err)
	}
	for name, fn := range map[string]func(a AppRecords) error{
		"an update of a deleted record": func(a AppRecords) error { return a.Update(ctx, id, 3, `{}`, AppWrite{By: w.alice}) },
		"a second delete":               func(a AppRecords) error { return a.Delete(ctx, id, 3, AppWrite{By: w.alice}) },
	} {
		if err := w.appWrite(w.openApp, nil, fn); !errors.Is(err, ErrRecordNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if after := w.scalar(`SELECT count(*) FROM record_history`); after != before+1 {
		t.Fatalf("history rows: %d, want %d", after, before+1)
	}
	if got := w.row(`SELECT data FROM records WHERE id = ?`, id); got != `{"title":"a"}` {
		t.Fatalf("the record changed: %s", got)
	}
}

func TestAnAppsWritesReserveWhatTheStoresWritesReserve(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.appCollection(w.openApp, emptyApp)
	var asked []int
	reserve := func(n int) error {
		asked = append(asked, n)
		return nil
	}
	var id int64
	steps := []func(a AppRecords) error{
		func(a AppRecords) (err error) {
			id, err = a.Create(ctx, `{"title":"a"}`, AppWrite{By: w.alice})
			return err
		},
		func(a AppRecords) error { return a.Update(ctx, id, 2, `{"title":"bb"}`, AppWrite{By: w.alice}) },
		func(a AppRecords) error { return a.Delete(ctx, id, 3, AppWrite{By: w.alice}) },
		func(a AppRecords) error { return a.Restore(ctx, id, 4, AppWrite{By: w.alice}) },
	}
	for _, fn := range steps {
		if err := w.appWrite(w.openApp, reserve, fn); err != nil {
			t.Fatal(err)
		}
	}
	if want := []int{2 * len(`{"title":"a"}`), 2 * len(`{"title":"bb"}`), len(`{"title":"bb"}`)}; !equalInts(asked, want) {
		t.Fatalf("reserved %v; want %v (a delete reserves nothing)", asked, want)
	}
	full := errors.New("full")
	for name, fn := range map[string]func(a AppRecords) error{
		"a create":  func(a AppRecords) error { _, err := a.Create(ctx, `{"title":"c"}`, AppWrite{By: w.alice}); return err },
		"an update": func(a AppRecords) error { return a.Update(ctx, id, 5, `{"title":"d"}`, AppWrite{By: w.alice}) },
	} {
		if err := w.appWrite(w.openApp, func(int) error { return full }, fn); !errors.Is(err, full) {
			t.Errorf("%s over the quota: %v", name, err)
		}
	}
	if err := w.appWrite(w.openApp, nil, func(a AppRecords) error { return a.Delete(ctx, id, 5, AppWrite{By: w.alice}) }); err != nil {
		t.Fatal(err)
	}
	if err := w.appWrite(w.openApp, func(int) error { return full }, func(a AppRecords) error {
		return a.Restore(ctx, id, 6, AppWrite{By: w.alice})
	}); !errors.Is(err, full) {
		t.Fatalf("a restore over the quota: %v", err)
	}
	if n := w.scalar(`SELECT count(*) FROM records`); n != 1 {
		t.Fatalf("records = %d", n)
	}
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestAnAppWithoutItsCollectionHasNoRecordsToWrite(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.exec(`DELETE FROM record_collections WHERE app_id = ?`, w.openApp)
	if err := w.appWrite(w.openApp, nil, func(AppRecords) error { return nil }); !errors.Is(err, ErrNoAppCollection) {
		t.Fatalf("opening: %v", err)
	}
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := DeclareApp(ctx, tx, w.openApp, decl(access.ScopeAll, nil), w.alice); !errors.Is(err, ErrNoAppCollection) {
		t.Fatalf("declaring: %v", err)
	}
}

func (w *world) declareApp(app int64, d Declaration) error {
	w.t.Helper()
	ctx := context.Background()
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	if err := DeclareApp(ctx, tx, app, d, w.erin); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func TestAnAppReleaseReplacesItsDeclarationAndKeepsTheOldFieldsAsRemoved(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	collection := w.appCollection(w.openApp, `{"fields":{"title":{"type":"string","max":10},"total":{"type":"number"}},"scope":"all"}`)
	if err := w.appWrite(w.openApp, nil, func(a AppRecords) error {
		_, err := a.Create(ctx, `{"title":"a","total":3}`, AppWrite{By: w.alice})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	next := decl(access.ScopeAll, map[string]Field{
		"title": {Type: String, Max: num(2), Required: true},
		"total": {Type: String},
		"note":  {Type: String, Required: true},
	})
	if err := w.declareApp(w.openApp, next); err != nil {
		t.Fatalf("a release that narrows, retypes and requires: %v", err)
	}
	c, st, err := scanCollection(w, collection)
	if err != nil {
		t.Fatal(err)
	}
	if c.Version != 2 || st.Fields["title"].Max == nil || *st.Fields["title"].Max != 2 || st.Fields["total"].Type != String {
		t.Fatalf("the declaration: %+v", st)
	}
	if len(st.Removed) != 0 {
		t.Fatalf("fields still declared are not removed: %+v", st.Removed)
	}
	if err := w.declareApp(w.openApp, decl(access.ScopeAll, map[string]Field{"note": {Type: String}})); err != nil {
		t.Fatal(err)
	}
	if _, st, _ = scanCollection(w, collection); st.Removed["title"].Type != String || st.Removed["total"].Type != String || len(st.Removed) != 2 {
		t.Fatalf("the removed fields: %+v", st.Removed)
	}
	if err := w.declareApp(w.openApp, decl(access.ScopeAll, map[string]Field{"note": {Type: String}})); err != nil {
		t.Fatal(err)
	}
	if got := w.row(`SELECT group_concat(version || ':' || op, ',') FROM (SELECT * FROM record_collection_history WHERE collection_id = ? ORDER BY id)`, collection); got != "2:change,3:change" {
		t.Fatalf("the collection's history: %s", got)
	}
	if got := w.row(`SELECT actor FROM record_collection_history WHERE collection_id = ? ORDER BY id DESC LIMIT 1`, collection); got != itoa(w.erin) {
		t.Fatalf("the publisher: %s", got)
	}
	if err := w.declareApp(w.openApp, decl("everyone", nil)); err == nil {
		t.Fatal("a declaration the store can't keep was taken")
	}
	if got := w.row(`SELECT data FROM records WHERE collection_id = ?`, collection); got != `{"title":"a","total":3}` {
		t.Fatalf("a release changed a record: %s", got)
	}
}

func scanCollection(w *world, id int64) (Collection, stored, error) {
	return scan(w.db.QueryRow(`SELECT c.id, s.workspace_id, c.space_id, c.space_generation, ifnull(c.app_id, 0), c.name,
		c.version, c.declaration, c.created_at, c.updated_at
		FROM record_collections c JOIN spaces s ON s.id = c.space_id WHERE c.id = ?`, id))
}

func TestTheStoresOwnRoutesNeverReachAnAppsRecords(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	collection := w.appCollection(w.openApp, `{"fields":{"title":{"type":"string"}},"scope":"all"}`)
	var id int64
	if err := w.appWrite(w.openApp, nil, func(a AppRecords) (err error) {
		if id, err = a.Create(ctx, `{"title":"kept"}`, AppWrite{By: w.alice}); err != nil {
			return err
		}
		gone, err := a.Create(ctx, `{"title":"gone"}`, AppWrite{By: w.alice})
		if err != nil {
			return err
		}
		return a.Delete(ctx, gone, 2, AppWrite{At: "2020-01-01T00:00:00.000Z", By: w.alice})
	}); err != nil {
		t.Fatal(err)
	}
	at := w.at(w.shared, w.openApp)
	if _, err := w.svc.Get(ctx, w.admin, at, AppCollection); !errors.Is(err, ErrNotFound) {
		t.Errorf("a get of the app's own collection: %v", err)
	}
	if list, err := w.svc.List(ctx, w.admin, at); err != nil || len(list) != 0 {
		t.Errorf("the app's collections: %+v, %v", list, err)
	}
	wantReason(t, declareErr(w, at), AppCollection, ReservedName)
	if _, err := w.svc.Records().Get(ctx, w.admin, at, AppCollection, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("a read of an app's record: %v", err)
	}
	if _, err := w.svc.Records().Create(ctx, Actor{ID: w.admin, Via: ViaAPI}, at, AppCollection, map[string]any{"title": "x"}, ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("a create in the app's own collection: %v", err)
	}
	exported, err := w.svc.Export(ctx, w.admin, at.Space)
	if err != nil || len(exported) != 0 {
		t.Errorf("the space's export: %+v, %v", exported, err)
	}
	if err := w.system(func(sw *SystemWriter) error {
		_, err := sw.Create(ctx, collection, map[string]any{"title": "x"}, System{Integration: 1, Action: "x"})
		return err
	}); !errors.Is(err, ErrNotFound) {
		t.Errorf("the system writer in the app's own collection: %v", err)
	}
	if n, err := CountDeletedBefore(ctx, w.db, cutBefore("9999-12-31T00:00:00.000Z")); err != nil || n != 0 {
		t.Errorf("the store counted an app's deleted record: %d, %v", n, err)
	}
	if n, err := PurgeDeleted(ctx, w.db, cutBefore("9999-12-31T00:00:00.000Z"), 10); err != nil || n != 0 {
		t.Errorf("the store's sweep removed an app's record: %d, %v", n, err)
	}
	if n := w.scalar(`SELECT count(*) FROM records WHERE collection_id = ?`, collection); n != 2 {
		t.Fatalf("records = %d", n)
	}
	plain := w.at(w.shared, 0)
	if _, err := w.svc.Declare(ctx, w.admin, plain, AppCollection, answers()); err != nil {
		t.Fatalf("a space's own collection named records: %v", err)
	}
}

func declareErr(w *world, at Place) error {
	_, err := w.svc.Declare(context.Background(), w.admin, at, AppCollection, answers())
	return err
}

func TestPurgeAppRecordsRemovesOnlyAnAppsDeletedRecords(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.appCollection(w.openApp, emptyApp)
	var live, gone int64
	if err := w.appWrite(w.openApp, nil, func(a AppRecords) (err error) {
		if live, err = a.Create(ctx, `{"title":"live"}`, AppWrite{By: w.alice}); err != nil {
			return err
		}
		if gone, err = a.Create(ctx, `{"title":"gone"}`, AppWrite{By: w.alice}); err != nil {
			return err
		}
		return a.Delete(ctx, gone, 2, AppWrite{By: w.alice})
	}); err != nil {
		t.Fatal(err)
	}
	plain := w.at(w.shared, 0)
	w.collection(w.alice, plain, "invoices", bills(access.ScopeAll))
	other := w.add(w.alice, plain, "invoices", map[string]any{"number": "A"})
	if err := w.svc.Records().Delete(ctx, Actor{ID: w.alice, Via: ViaAPI}, plain, "invoices", other.ID, 1); err != nil {
		t.Fatal(err)
	}
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	n, err := PurgeAppRecords(ctx, tx, []int64{live, gone, other.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("purged %d", n)
	}
	if got := w.row(`SELECT group_concat(id || ':' || (SELECT count(*) FROM record_history h WHERE h.record_id = r.id), ',') FROM (SELECT id FROM records ORDER BY id) r`); got != itoa(live)+":1,"+itoa(other.ID)+":2" {
		t.Fatalf("what is left: %s", got)
	}
}
