package recordstore

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/retention"
)

func (w *world) createApp(app int64, raw string) int64 {
	w.t.Helper()
	var id int64
	if err := w.appWrite(app, nil, func(a AppRecords) (err error) {
		id, err = a.Create(context.Background(), raw, AppWrite{By: w.alice})
		return err
	}); err != nil {
		w.t.Fatal(err)
	}
	return id
}

func TestAnAppsWriteWithoutATimeIsStampedOnceWithTheTimeOfTheWrite(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.appCollection(w.openApp, emptyApp)
	before := retention.Stamp(time.Now())
	id := w.createApp(w.openApp, `{"title":"a"}`)
	steps := []func(a AppRecords) error{
		func(a AppRecords) error { return a.Update(ctx, id, 2, `{"title":"b"}`, AppWrite{By: w.alice}) },
		func(a AppRecords) error { return a.Delete(ctx, id, 3, AppWrite{By: w.alice}) },
	}
	for _, fn := range steps {
		if err := w.appWrite(w.openApp, nil, fn); err != nil {
			t.Fatal(err)
		}
	}
	after := retention.Stamp(time.Now())
	stamps := strings.Split(w.row(`SELECT concat_ws('|', created_at, updated_at, deleted_at) FROM records WHERE id = ?`, id), "|")
	history := strings.Split(w.row(`SELECT group_concat(at, '|') FROM (SELECT at FROM record_history WHERE record_id = ? ORDER BY version)`, id), "|")
	if len(stamps) != 3 || len(history) != 3 {
		t.Fatalf("stamps %v, history %v", stamps, history)
	}
	for _, s := range append(stamps, history...) {
		if _, err := time.Parse(retention.StampFormat, s); err != nil || s < before || s > after {
			t.Fatalf("a stamp outside the write: %q (%v, %s..%s)", s, err, before, after)
		}
	}
	if stamps[0] != history[0] || stamps[1] != history[1] || stamps[2] != history[2] {
		t.Fatalf("the record's times %v differ from its history's %v", stamps, history)
	}
	window := retention.Stamp(time.Now().Add(-time.Hour))
	if n := w.scalar(`SELECT count(*) FROM records WHERE deleted_at IS NOT NULL AND deleted_at < ?`, window); n != 0 {
		t.Fatalf("a delete without a time is already past an hour's window: %d", n)
	}
}

func TestARestoreOverTheQuotaLeavesTheRecordDeletedInItsTransaction(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.appCollection(w.openApp, emptyApp)
	id := w.createApp(w.openApp, `{"title":"a"}`)
	if err := w.appWrite(w.openApp, nil, func(a AppRecords) error { return a.Delete(ctx, id, 2, AppWrite{By: w.alice}) }); err != nil {
		t.Fatal(err)
	}
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	full := errors.New("full")
	var asked []int
	a, err := OpenApp(ctx, tx, w.openApp, func(n int) error {
		asked = append(asked, n)
		return full
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Restore(ctx, id, 3, AppWrite{By: w.alice}); !errors.Is(err, full) {
		t.Fatalf("restore: %v", err)
	}
	if len(asked) != 1 || asked[0] != len(`{"title":"a"}`) {
		t.Fatalf("reserved %v", asked)
	}
	var deleted bool
	var version int64
	if err := tx.QueryRowContext(ctx, `SELECT deleted_at IS NOT NULL, version FROM records WHERE id = ?`, id).Scan(&deleted, &version); err != nil {
		t.Fatal(err)
	}
	if !deleted || version != 2 {
		t.Fatalf("after a refused restore: deleted %v, version %d", deleted, version)
	}
}

func TestAnAppsUpdateChecksTheVersionBeforeItReserves(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.appCollection(w.openApp, emptyApp)
	id := w.createApp(w.openApp, `{"title":"a"}`)
	gone := w.createApp(w.openApp, `{"title":"gone"}`)
	if err := w.appWrite(w.openApp, nil, func(a AppRecords) error { return a.Delete(ctx, gone, 2, AppWrite{By: w.alice}) }); err != nil {
		t.Fatal(err)
	}
	full := errors.New("full")
	for name, fn := range map[string]func(a AppRecords) error{
		"a stale version":    func(a AppRecords) error { return a.Update(ctx, id, 3, `{"title":"b"}`, AppWrite{By: w.alice}) },
		"a deleted record":   func(a AppRecords) error { return a.Update(ctx, gone, 3, `{"title":"b"}`, AppWrite{By: w.alice}) },
		"a restore of alive": func(a AppRecords) error { return a.Restore(ctx, id, 2, AppWrite{By: w.alice}) },
	} {
		if err := w.appWrite(w.openApp, func(int) error { return full }, fn); !errors.Is(err, ErrRecordNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAnAppsIdenticalUpdateChangesNothing(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.appCollection(w.openApp, emptyApp)
	id := w.createApp(w.openApp, `{"title":"a"}`)
	stamp := w.row(`SELECT updated_at FROM records WHERE id = ?`, id)
	var asked []int
	if err := w.appWrite(w.openApp, func(n int) error {
		asked = append(asked, n)
		return nil
	}, func(a AppRecords) error {
		return a.Update(ctx, id, 2, `{"title":"a"}`, AppWrite{At: "2027-01-01T00:00:00.000Z", By: w.bob})
	}); err != nil {
		t.Fatal(err)
	}
	if got := w.row(`SELECT concat_ws('|', version, updated_at, updated_by) FROM records WHERE id = ?`, id); got != "1|"+stamp+"|"+itoa(w.alice) {
		t.Fatalf("the record after an identical update: %s", got)
	}
	if n := w.scalar(`SELECT count(*) FROM record_history WHERE record_id = ?`, id); n != 1 || len(asked) != 0 {
		t.Fatalf("history %d, reserved %v", n, asked)
	}
}

func TestAnAppsBatchOfUpdatesIsAllOrNothing(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.appCollection(w.openApp, emptyApp)
	other := w.app(w.shared)
	w.appCollection(other, emptyApp)
	one, two, foreign := w.createApp(w.openApp, `{"title":"a"}`), w.createApp(w.openApp, `{"title":"b"}`), w.createApp(other, `{"title":"c"}`)
	update := func(second AppUpdate) error {
		return w.appWrite(w.openApp, nil, func(a AppRecords) error {
			return a.UpdateAll(ctx, []AppUpdate{{ID: one, Version: 2, Data: `{"title":"<x>\n"}`}, second}, AppWrite{By: w.bob})
		})
	}
	for name, second := range map[string]AppUpdate{
		"a stale version":      {ID: two, Version: 3, Data: `{"title":"y"}`},
		"another app's record": {ID: foreign, Version: 2, Data: `{"title":"y"}`},
	} {
		if err := update(second); !errors.Is(err, ErrRecordNotFound) {
			t.Fatalf("%s: %v", name, err)
		}
		if n := w.scalar(`SELECT count(*) FROM records WHERE version > 1`); n != 0 {
			t.Fatalf("%s: %d records changed", name, n)
		}
	}
	if err := update(AppUpdate{ID: two, Version: 2, Data: `{"title":"y"}`}); err != nil {
		t.Fatal(err)
	}
	if got := w.row(`SELECT data FROM record_history WHERE record_id = ? AND version = 2`, one); got != `{"title":"<x>\n"}` {
		t.Fatalf("history = %s", got)
	}
}

func TestOpenAppRefusesAnArchivedSpaceAndAStaleGeneration(t *testing.T) {
	w := newWorld(t)
	archivedApp := w.app(w.archived)
	w.appCollection(archivedApp, emptyApp)
	if err := w.appWrite(archivedApp, nil, func(AppRecords) error { return nil }); !errors.Is(err, ErrForbidden) {
		t.Fatalf("an archived space: %v", err)
	}
	w.appCollection(w.openApp, emptyApp)
	w.exec(`UPDATE record_collections SET space_generation = space_generation + 1000 WHERE app_id = ?`, w.openApp)
	if err := w.appWrite(w.openApp, nil, func(AppRecords) error { return nil }); !errors.Is(err, ErrNoAppCollection) {
		t.Fatalf("a stale generation: %v", err)
	}
}

func TestAnAppsWriteRefusesABadSource(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.appCollection(w.openApp, emptyApp)
	id := w.createApp(w.openApp, `{"title":"a"}`)
	for name, by := range map[string]AppWrite{
		"an integration and an effect": {Integration: 1, Effect: 2},
		"an effect and a publication":  {Effect: 1, Publication: 2},
		"a negative person":            {By: -1},
		"a negative integration":       {Integration: -1},
		"a negative effect":            {Effect: -1},
		"a negative publication":       {Publication: -1},
		"a long action":                {By: w.alice, Action: "a" + strings.Repeat("b", 64)},
		"a bad action":                 {By: w.alice, Action: "Pay now"},
		"a control in the token":       {By: w.alice, Token: "lap\ntop"},
		"a long token":                 {By: w.alice, Token: strings.Repeat("t", maxToken+1)},
	} {
		for op, fn := range map[string]func(a AppRecords) error{
			"create": func(a AppRecords) error { _, err := a.Create(ctx, `{"title":"x"}`, by); return err },
			"update": func(a AppRecords) error { return a.Update(ctx, id, 2, `{"title":"y"}`, by) },
			"delete": func(a AppRecords) error { return a.Delete(ctx, id, 2, by) },
		} {
			t.Run(name+" on "+op, func(t *testing.T) { wantReason(t, w.appWrite(w.openApp, nil, fn), "", BadActor) })
		}
	}
	at := w.at(w.shared, w.openApp)
	here := w.scalar(`INSERT INTO publications (workspace_id, space_id, space_generation, kind, subject, token_hash, token_hint, title, created_by)
		VALUES (?, ?, ?, 'app_form', 'x', 'h', 'h', 'Form', ?) RETURNING id`, w.ws, w.shared, at.Space.Generation, w.alice)
	away := w.scalar(`INSERT INTO publications (workspace_id, space_id, space_generation, kind, subject, token_hash, token_hint, title, created_by)
		SELECT ?, id, generation, 'app_form', 'x', 'h2', 'h', 'Form', ? FROM spaces WHERE id = ? RETURNING id`, w.ws, w.alice, w.alicePrivate)
	for _, p := range []int64{away, away + 100} {
		wantReason(t, w.appWrite(w.openApp, nil, func(a AppRecords) error {
			_, err := a.Create(ctx, `{"title":"x"}`, AppWrite{Publication: p, Action: "form.submit"})
			return err
		}), "", BadPublication)
	}
	if err := w.appWrite(w.openApp, nil, func(a AppRecords) error {
		_, err := a.Create(ctx, `{"title":"x"}`, AppWrite{Publication: here, Action: "form.submit"})
		return err
	}); err != nil {
		t.Fatalf("a publication of the app's space: %v", err)
	}
	if n := w.scalar(`SELECT count(*) FROM records`); n != 2 {
		t.Fatalf("records = %d", n)
	}
}

func TestTheStoresOtherRoutesNeverReachAnAppsCollection(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.appCollection(w.openApp, `{"fields":{"question":{"type":"string"}},"scope":"all"}`)
	w.appCollection(w.otherApp, `{"fields":{"question":{"type":"string"}},"scope":"all"}`)
	w.createApp(w.openApp, `{"question":"kept"}`)
	at := w.at(w.shared, w.openApp)
	if _, err := w.svc.Change(ctx, w.admin, at, AppCollection, 1, answers()); !errors.Is(err, ErrNotFound) {
		t.Errorf("a change of the app's collection: %v", err)
	}
	if _, err := w.svc.Erase(ctx, w.admin, at, AppCollection, 1, "question"); !errors.Is(err, ErrNotFound) {
		t.Errorf("an erase in the app's collection: %v", err)
	}
	_, err := w.svc.Import(ctx, Actor{ID: w.admin, Via: ViaAPI}, at, []Exported{{Name: AppCollection, AppID: w.openApp, Declaration: answers()}})
	wantReason(t, err, AppCollection, ReservedName)
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	spec := LinkSpec{Filters: []Filter{{Field: "question", Op: "eq", Value: "kept"}}, Fields: []string{"question"}}
	if _, err := w.svc.CheckLinkTx(ctx, tx, w.admin, at, AppCollection, spec); !errors.Is(err, ErrNotFound) {
		t.Errorf("a link to the app's collection: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, w.otherShared, w.stranger)
	away := w.at(w.otherShared, w.otherApp)
	if _, err := w.svc.Get(ctx, w.admin, away, AppCollection); err == nil {
		t.Errorf("an app in another workspace was read")
	}
	if _, err := w.svc.Get(ctx, w.stranger, away, AppCollection); !errors.Is(err, ErrNotFound) {
		t.Errorf("its own workspace's admin reached an app's collection: %v", err)
	}
	if n := w.scalar(`SELECT count(*) FROM record_collections WHERE app_id IS NOT NULL AND version <> 1`); n != 0 {
		t.Fatalf("an app's collection changed: %d", n)
	}
}
