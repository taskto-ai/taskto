package recordstore

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/recordaccess"
)

func TestAnUpdateMergesAndAStaleVersionGetsTheCurrentRow(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "invoices", bills(access.ScopeAll))
	records := w.svc.Records()
	r := w.add(w.alice, at, "invoices", map[string]any{"number": "A", "total": 5, "issued": "2026-01-01"})
	up, err := records.Update(ctx, Actor{ID: w.carol, Via: ViaAgent}, at, "invoices", r.ID, 1, map[string]any{"total": 9, "issued": nil})
	if err != nil || up.Version != 2 || up.Data["number"] != "A" || fmt.Sprint(up.Data["total"]) != "9" || up.Data["issued"] != nil {
		t.Fatalf("merged: %+v, %v", up, err)
	}
	if *up.CreatedBy != w.alice {
		t.Fatalf("an update changed the creator: %d", *up.CreatedBy)
	}
	_, err = records.Update(ctx, Actor{ID: w.alice, Via: ViaApp}, at, "invoices", r.ID, 1, map[string]any{"total": 1})
	var conflict *ConflictError
	if !errors.As(err, &conflict) || !errors.Is(err, ErrConflict) || conflict.Current.Version != 2 || fmt.Sprint(conflict.Current.Data["total"]) != "9" {
		t.Fatalf("a stale version: %v", err)
	}
	for _, tc := range []struct {
		fields map[string]any
		want   Reason
	}{
		{map[string]any{"number": nil}, MissingField},
		{map[string]any{"secret": 1}, UnknownField},
		{map[string]any{"total": "nine"}, BadValue},
	} {
		_, err := records.Update(ctx, Actor{ID: w.alice, Via: ViaApp}, at, "invoices", r.ID, 2, tc.fields)
		var e *Error
		if !errors.As(err, &e) || e.Reason != tc.want {
			t.Errorf("update %v: %v; want %s", tc.fields, err, tc.want)
		}
	}
	var op, via string
	var actor, version int64
	if err := w.db.QueryRow(`SELECT op, via, actor, version FROM record_history WHERE record_id = ? ORDER BY id DESC LIMIT 1`, r.ID).
		Scan(&op, &via, &actor, &version); err != nil {
		t.Fatal(err)
	}
	if op != "update" || via != "agent" || actor != w.carol || version != 2 {
		t.Fatalf("history: %s %s by %d at %d", op, via, actor, version)
	}
	if err := records.Delete(ctx, Actor{ID: w.alice, Via: ViaCLI}, at, "invoices", r.ID, 1); !errors.Is(err, ErrConflict) {
		t.Fatalf("a delete at a stale version: %v", err)
	}
	if err := records.Delete(ctx, Actor{ID: w.alice, Via: ViaCLI}, at, "invoices", r.ID, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := records.Get(ctx, w.alice, at, "invoices", r.ID); !errors.Is(err, ErrRecordNotFound) {
		t.Fatalf("a deleted record: %v", err)
	}
	if n := w.scalar(`SELECT count(*) FROM record_history WHERE record_id = ? AND op = 'delete' AND via = 'cli' AND json_extract(data, '$.total') = 9`, r.ID); n != 1 {
		t.Fatal("the delete left no history row with the row it removed")
	}
	again := w.add(w.alice, at, "invoices", map[string]any{"number": "B"})
	if again.ID == r.ID {
		t.Fatal("a deleted record's id was given again")
	}
}

func TestWhoMayUpdateAndDelete(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	shared, appAt := w.at(w.shared, 0), w.at(w.shared, w.rolesApp)
	w.grant(w.rolesApp, w.bob, access.AppReader)
	w.collection(w.alice, shared, "own", bills(access.ScopeOwn))
	w.collection(w.alice, shared, "all", bills(access.ScopeAll))
	w.collection(w.erin, appAt, "all", bills(access.ScopeAll))
	ownCarol := w.add(w.carol, shared, "own", map[string]any{"number": "C"})
	allCarol := w.add(w.carol, shared, "all", map[string]any{"number": "C"})
	appCarol := w.add(w.carol, appAt, "all", map[string]any{"number": "C"})
	records := w.svc.Records()
	cases := []struct {
		name string
		who  int64
		at   Place
		col  string
		id   int64
		want error
	}{
		{"an editor, another's row of an own collection", w.alice, shared, "own", ownCarol.ID, ErrRecordNotFound},
		{"a viewer", w.bob, shared, "all", allCarol.ID, recordaccess.ErrForbidden},
		{"an app user, another's row", w.alice, appAt, "all", appCarol.ID, ErrRecordNotFound},
		{"an app reader", w.bob, appAt, "all", appCarol.ID, recordaccess.ErrForbidden},
		{"a member outside the space", w.mallory, shared, "all", allCarol.ID, access.ErrNotFound},
		{"another workspace's admin", w.stranger, shared, "all", allCarol.ID, access.ErrNotFound},
		{"a row of another collection", w.alice, shared, "all", ownCarol.ID, ErrRecordNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := records.Update(ctx, Actor{ID: tc.who, Via: ViaAPI}, tc.at, tc.col, tc.id, 1, map[string]any{"total": 1}); !errors.Is(err, tc.want) {
				t.Errorf("update: %v; want %v", err, tc.want)
			}
			if err := records.Delete(ctx, Actor{ID: tc.who, Via: ViaAPI}, tc.at, tc.col, tc.id, 1); !errors.Is(err, tc.want) {
				t.Errorf("delete: %v; want %v", err, tc.want)
			}
		})
	}
	if n := w.scalar(`SELECT count(*) FROM records WHERE version = 1`); n != 3 {
		t.Fatalf("rows left unchanged = %d; want 3", n)
	}
	if _, err := records.Update(ctx, Actor{ID: w.alice, Via: ViaAPI}, shared, "all", allCarol.ID, 1, map[string]any{"total": 1}); err != nil {
		t.Fatalf("an editor, another's row of an all collection: %v", err)
	}
	if err := records.Delete(ctx, Actor{ID: w.carol, Via: ViaApp}, appAt, "all", appCarol.ID, 1); err != nil {
		t.Fatalf("the app's data_manager: %v", err)
	}
}

func TestARoleRemovedBeforeTheWriteTransactionStopsTheWrite(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, w.rolesApp)
	w.collection(w.erin, at, "all", bills(access.ScopeAll))
	r := w.add(w.alice, at, "all", map[string]any{"number": "A"})
	w.exec(`DELETE FROM app_roles WHERE app_id = ? AND user_id = ?`, w.rolesApp, w.alice)
	records := w.svc.Records()
	writes := []func() error{
		func() error {
			_, err := records.Update(ctx, Actor{ID: w.alice, Via: ViaApp}, at, "all", r.ID, 1, map[string]any{"total": 1})
			return err
		},
		func() error {
			_, err := records.Create(ctx, Actor{ID: w.alice, Via: ViaApp}, at, "all", map[string]any{"number": "B"}, "")
			return err
		},
		func() error { return records.Delete(ctx, Actor{ID: w.alice, Via: ViaApp}, at, "all", r.ID, 1) },
	}
	for i, write := range writes {
		w.grant(w.rolesApp, w.alice, access.AppUser)
		w.svc.beforeWrite = func() {
			w.exec(`DELETE FROM app_roles WHERE app_id = ? AND user_id = ?`, w.rolesApp, w.alice)
		}
		if err := write(); !errors.Is(err, access.ErrAppNotFound) {
			t.Fatalf("write %d after the role's removal: %v", i, err)
		}
	}
	if n := w.scalar(`SELECT count(*) FROM records WHERE version = 1`); n != 1 {
		t.Fatalf("records = %d; want only the first, unchanged", n)
	}
}

func TestARevokeCannotLandBetweenTheCheckAndTheWrite(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, w.rolesApp)
	w.collection(w.erin, at, "all", bills(access.ScopeAll))
	r := w.add(w.alice, at, "all", map[string]any{"number": "A"})
	records := w.svc.Records()
	writes := []func() error{
		func() error {
			_, err := records.Update(ctx, Actor{ID: w.alice, Via: ViaApp}, at, "all", r.ID, 1, map[string]any{"total": 1})
			return err
		},
		func() error {
			_, err := records.Create(ctx, Actor{ID: w.alice, Via: ViaApp}, at, "all", map[string]any{"number": "B"}, "")
			return err
		},
		func() error { return records.Delete(ctx, Actor{ID: w.alice, Via: ViaApp}, at, "all", r.ID, 1) },
	}
	for i, write := range writes {
		revoke, err := w.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := revoke.ExecContext(ctx, `DELETE FROM app_roles WHERE app_id = ? AND user_id = ?`, w.rolesApp, w.alice); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- write() }()
		select {
		case err := <-done:
			_ = revoke.Rollback()
			t.Fatalf("write %d ran while a revoke held the write lock: %v", i, err)
		case <-time.After(300 * time.Millisecond):
		}
		if err := revoke.Commit(); err != nil {
			t.Fatal(err)
		}
		if err := <-done; !errors.Is(err, access.ErrAppNotFound) {
			t.Fatalf("write %d after a revoke that committed while it waited: %v", i, err)
		}
		w.grant(w.rolesApp, w.alice, access.AppUser)
	}
	if n := w.scalar(`SELECT count(*) FROM records WHERE version = 1`); n != 1 {
		t.Fatalf("records = %d; want only the first, unchanged", n)
	}
}

func TestEveryWriteRefusesAnUnknownVia(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "invoices", bills(access.ScopeAll))
	r := w.add(w.alice, at, "invoices", map[string]any{"number": "A"})
	records := w.svc.Records()
	for _, via := range []Via{"", "browser"} {
		by := Actor{ID: w.alice, Via: via}
		_, err := records.Update(ctx, by, at, "invoices", r.ID, 1, map[string]any{"total": 1})
		wantReason(t, err, "", BadVia)
		wantReason(t, records.Delete(ctx, by, at, "invoices", r.ID, 1), "", BadVia)
	}
	got, err := records.Get(ctx, w.alice, at, "invoices", r.ID)
	if err != nil || got.Version != 1 {
		t.Fatalf("the record after refused writes: %+v, %v", got, err)
	}
	if n := w.scalar(`SELECT count(*) FROM record_history WHERE record_id = ?`, r.ID); n != 1 {
		t.Fatalf("history rows = %d; want only the create", n)
	}
}

func TestHistoryFollowsTheRecordsScope(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	shared, appAt := w.at(w.shared, 0), w.at(w.shared, w.rolesApp)
	w.collection(w.alice, shared, "own", bills(access.ScopeOwn))
	w.collection(w.erin, appAt, "all", bills(access.ScopeAll))
	records := w.svc.Records()
	mine := w.add(w.carol, shared, "own", map[string]any{"number": "C"})
	if _, err := records.Update(ctx, Actor{ID: w.carol, Via: ViaApp}, shared, "own", mine.ID, 1, map[string]any{"total": 3}); err != nil {
		t.Fatal(err)
	}
	h, err := records.History(ctx, w.carol, shared, "own", mine.ID)
	if err != nil || len(h) != 2 || h[0].Op != "create" || h[1].Op != "update" || h[1].Via != ViaApp || *h[1].Actor != w.carol {
		t.Fatalf("the creator's history: %+v, %v", h, err)
	}
	if _, err := records.History(ctx, w.alice, shared, "own", mine.ID); !errors.Is(err, ErrRecordNotFound) {
		t.Fatalf("another editor read the history of a row they don't see: %v", err)
	}
	if err := records.Delete(ctx, Actor{ID: w.carol, Via: ViaApp}, shared, "own", mine.ID, 2); err != nil {
		t.Fatal(err)
	}
	for who, want := range map[int64]error{w.carol: nil, w.alice: ErrRecordNotFound, w.admin: nil} {
		if h, err := records.History(ctx, who, shared, "own", mine.ID); !errors.Is(err, want) || (err == nil && len(h) != 3) {
			t.Errorf("user %d, a deleted record's history: %d entries, %v; want %v", who, len(h), err, want)
		}
	}
	appRow := w.add(w.alice, appAt, "all", map[string]any{"number": "A"})
	if err := records.Delete(ctx, Actor{ID: w.alice, Via: ViaApp}, appAt, "all", appRow.ID, 1); err != nil {
		t.Fatal(err)
	}
	if h, err := records.History(ctx, w.alice, appAt, "all", appRow.ID); err != nil || len(h) != 2 {
		t.Fatalf("an app user's own deleted record's history: %+v, %v", h, err)
	}
	w.grant(w.rolesApp, w.bob, access.AppUser)
	if _, err := records.History(ctx, w.bob, appAt, "all", appRow.ID); !errors.Is(err, ErrRecordNotFound) {
		t.Fatalf("another app user read a deleted record's history: %v", err)
	}
	if h, err := records.History(ctx, w.carol, appAt, "all", appRow.ID); err != nil || len(h) != 2 {
		t.Fatalf("the app's data_manager: %+v, %v", h, err)
	}
	if _, err := records.History(ctx, w.admin, shared, "own", appRow.ID); !errors.Is(err, ErrRecordNotFound) {
		t.Fatalf("a deleted record's history through another collection: %v", err)
	}
	if _, err := records.History(ctx, w.mallory, shared, "own", mine.ID); !errors.Is(err, access.ErrNotFound) {
		t.Fatalf("a member outside the space: %v", err)
	}
	if _, err := PurgeDeleted(ctx, w.db, cutBefore("9999-12-31T00:00:00.000Z"), 10); err != nil {
		t.Fatal(err)
	}
	for _, who := range []int64{w.carol, w.admin} {
		if _, err := records.History(ctx, who, shared, "own", mine.ID); !errors.Is(err, ErrRecordNotFound) {
			t.Fatalf("user %d read a purged record's history: %v", who, err)
		}
	}
}

func TestAnEmptyCollectionTakesAnyChange(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "invoices", bills(access.ScopeOwn))
	secret := plus(bills(access.ScopeOwn), "pin", Field{Type: String, WriteOnly: true})
	c, err := w.svc.Change(ctx, w.alice, at, "invoices", 1, secret)
	if err != nil {
		t.Fatal(err)
	}
	r := w.add(w.alice, at, "invoices", map[string]any{"number": "A", "total": 5, "pin": "1234"})
	retyped := plus(secret, "total", Field{Type: String})
	revealed := plus(bills(access.ScopeOwn), "pin", Field{Type: String})
	for _, d := range []Declaration{retyped, revealed, bills(access.ScopeAll), plus(secret, "due", Field{Type: Date, Required: true})} {
		if _, err := w.svc.Change(ctx, w.alice, at, "invoices", c.Version, d); err == nil {
			t.Fatalf("a refused change of a collection with a row was allowed: %+v", d)
		}
	}
	if err := w.svc.Records().Delete(ctx, Actor{ID: w.alice, Via: ViaAPI}, at, "invoices", r.ID, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Change(ctx, w.alice, at, "invoices", c.Version, bills(access.ScopeAll)); err == nil {
		t.Fatal("a collection whose records are all deleted, and so restorable, took a widening change")
	}
	w.exec(`UPDATE records SET deleted_at = '2000-01-01T00:00:00.000Z' WHERE id = ?`, r.ID)
	if _, err := PurgeDeleted(ctx, w.db, cutBefore("2001-01-01T00:00:00.000Z"), 10); err != nil {
		t.Fatal(err)
	}
	wide := plus(plus(bills(access.ScopeAll), "total", Field{Type: String}), "pin", Field{Type: String})
	wide.Fields["due"] = Field{Type: Date, Required: true}
	c, err = w.svc.Change(ctx, w.alice, at, "invoices", c.Version, wide)
	if err != nil || c.Declaration.Scope != access.ScopeAll || c.Removed != nil || c.Version != 3 || c.Declaration.Fields["total"].Type != String {
		t.Fatalf("an empty collection's change: %+v, %v", c, err)
	}
	if n := w.scalar(`SELECT count(*) FROM record_history WHERE record_id = ?`, r.ID); n != 0 {
		t.Fatalf("the sweep left %d history rows of the record it removed", n)
	}
	if n := w.scalar(`SELECT count(*) FROM record_collection_history WHERE op = 'change'`); n != 2 {
		t.Fatalf("change history rows = %d", n)
	}
}
