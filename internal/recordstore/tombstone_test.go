package recordstore

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/quota"
)

func TestADeleteIsATombstoneThatWhoeverMayChangeItRestores(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	appAt := w.at(w.shared, w.rolesApp)
	w.collection(w.erin, appAt, "all", bills(access.ScopeAll))
	w.grant(w.rolesApp, w.bob, access.AppReader)
	records := w.svc.Records()
	r := w.add(w.alice, appAt, "all", map[string]any{"number": "A"})
	w.add(w.alice, appAt, "all", map[string]any{"number": "B"})
	w.add(w.alice, appAt, "all", map[string]any{"number": "C"})
	if err := records.Delete(ctx, Actor{ID: w.alice, Via: ViaApp}, appAt, "all", r.ID, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := records.Get(ctx, w.alice, appAt, "all", r.ID); !errors.Is(err, ErrRecordNotFound) {
		t.Fatalf("a get of a deleted record: %v", err)
	}
	if _, err := records.Update(ctx, Actor{ID: w.alice, Via: ViaApp}, appAt, "all", r.ID, 2, map[string]any{"total": 1}); !errors.Is(err, ErrRecordNotFound) {
		t.Fatalf("an update of a deleted record: %v", err)
	}
	live, err := w.list(w.alice, appAt, "all", Query{Limit: 1})
	if err != nil || live.Count != 2 || numbers(live)[0] != "B" || live.Next == "" {
		t.Fatalf("the live list: %+v, %v", live, err)
	}
	gone, err := w.list(w.bob, appAt, "all", Query{Deleted: true})
	if err != nil || gone.Count != 1 || gone.Records[0].DeletedAt == nil || *gone.Records[0].DeletedBy != w.alice || gone.Records[0].Version != 2 {
		t.Fatalf("a reader's list of deleted records: %+v, %v", gone, err)
	}
	var e *Error
	if _, err := w.list(w.bob, appAt, "all", Query{Cursor: live.Next, Deleted: true, Limit: 1}); !errors.As(err, &e) || e.Reason != BadCursor {
		t.Fatalf("a live list's cursor on the deleted list: %v", err)
	}
	if _, err := records.Restore(ctx, Actor{ID: w.bob, Via: ViaApp}, appAt, "all", r.ID, 2); err == nil {
		t.Fatal("a reader restored a record")
	}
	var conflict *ConflictError
	if _, err := records.Restore(ctx, Actor{ID: w.alice, Via: ViaApp}, appAt, "all", r.ID, 1); !errors.As(err, &conflict) || conflict.Current.DeletedAt == nil {
		t.Fatalf("a restore at a stale version: %v", err)
	}
	back, err := records.Restore(ctx, Actor{ID: w.carol, Via: ViaAgent}, appAt, "all", r.ID, 2)
	if err != nil || back.DeletedAt != nil || back.Version != 3 || back.Data["number"] != "A" || *back.CreatedBy != w.alice {
		t.Fatalf("a data_manager's restore: %+v, %v", back, err)
	}
	if _, err := records.Restore(ctx, Actor{ID: w.carol, Via: ViaAgent}, appAt, "all", r.ID, 3); !errors.As(err, &conflict) || conflict.Current.DeletedAt != nil {
		t.Fatalf("a restore of a live record: %v", err)
	}
	h, err := records.History(ctx, w.alice, appAt, "all", r.ID)
	if err != nil || len(h) != 3 || h[1].Op != "delete" || h[1].Version != 2 || h[2].Op != "restore" || h[2].Version != 3 || *h[2].Actor != w.carol {
		t.Fatalf("the history: %+v, %v", h, err)
	}
}

func TestARestoreFollowsTheScopeAndTheCurrentDeclaration(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "own", bills(access.ScopeOwn))
	records := w.svc.Records()
	r := w.add(w.alice, at, "own", map[string]any{"number": "A", "total": 5})
	if err := records.Delete(ctx, Actor{ID: w.alice, Via: ViaApp}, at, "own", r.ID, 1); err != nil {
		t.Fatal(err)
	}
	for _, who := range []int64{w.carol, w.mallory} {
		if _, err := records.Restore(ctx, Actor{ID: who, Via: ViaApp}, at, "own", r.ID, 2); err == nil {
			t.Fatalf("user %d restored another person's record", who)
		}
		if p, err := w.list(who, at, "own", Query{Deleted: true}); err == nil && p.Count != 0 {
			t.Fatalf("user %d listed another person's deleted record", who)
		}
	}
	d := bills(access.ScopeOwn)
	f := d.Fields["total"]
	f.Max = num(4)
	d.Fields["total"] = f
	if _, err := w.svc.Change(ctx, w.alice, at, "own", 1, d); err == nil {
		t.Fatal("a collection with a deleted record took a narrower limit")
	}
	w.exec(`UPDATE record_collections SET declaration = json_set(declaration, '$.fields.total.max', 4) WHERE name = 'own'`)
	var e *Error
	if _, err := records.Restore(ctx, Actor{ID: w.alice, Via: ViaApp}, at, "own", r.ID, 2); !errors.As(err, &e) || e.Reason != BadValue || e.Field != "total" {
		t.Fatalf("a restore of a row the declaration no longer takes: %v", err)
	}
	if n := w.scalar(`SELECT count(*) FROM records WHERE id = ? AND deleted_at IS NOT NULL`, r.ID); n != 1 {
		t.Fatal("a refused restore changed the row")
	}
}

func TestTheSweepRemovesOldTombstonesWithTheirHistory(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "all", bills(access.ScopeAll))
	records := w.svc.Records()
	var ids []int64
	for _, n := range []string{"old", "older", "new", "live"} {
		r := w.add(w.alice, at, "all", map[string]any{"number": n})
		ids = append(ids, r.ID)
		if n != "live" {
			if err := records.Delete(ctx, Actor{ID: w.alice, Via: ViaApp}, at, "all", r.ID, 1); err != nil {
				t.Fatal(err)
			}
		}
	}
	w.exec(`UPDATE records SET deleted_at = '2026-01-01T00:00:00.000Z' WHERE id IN (?, ?)`, ids[0], ids[1])
	if n, err := CountDeletedBefore(ctx, w.db, cutBefore("2026-06-01T00:00:00.000Z")); err != nil || n != 2 {
		t.Fatalf("counted %d, %v", n, err)
	}
	if n, err := PurgeDeleted(ctx, w.db, cutBefore("2026-06-01T00:00:00.000Z"), 1); err != nil || n != 1 {
		t.Fatalf("a batch of one removed %d, %v", n, err)
	}
	if n, err := PurgeDeleted(ctx, w.db, cutBefore("2026-06-01T00:00:00.000Z"), 10); err != nil || n != 1 {
		t.Fatalf("the second batch removed %d, %v", n, err)
	}
	if n := w.scalar(`SELECT count(*) FROM records`); n != 2 {
		t.Fatalf("records left: %d", n)
	}
	if n := w.scalar(`SELECT count(*) FROM record_history WHERE record_id IN (?, ?)`, ids[0], ids[1]); n != 0 {
		t.Fatalf("history rows of removed records: %d", n)
	}
	if n := w.scalar(`SELECT count(*) FROM record_history WHERE record_id = ?`, ids[2]); n != 2 {
		t.Fatalf("a recent tombstone's history: %d", n)
	}
	want := w.scalar(`SELECT (SELECT sum(length(data)) FROM records) + (SELECT sum(length(data)) FROM record_history)`)
	if got := w.scalar(`SELECT stored_bytes FROM record_collections WHERE NOT (app_id IS NOT NULL AND name = 'records')`); got != want {
		t.Fatalf("stored bytes after the sweep: %d; want %d", got, want)
	}
}

func TestACreateRetriedAfterItsRecordWasDeletedIsRefused(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "invoices", bills(access.ScopeAll))
	records := w.svc.Records()
	by := Actor{ID: w.alice, Via: ViaAPI}
	first, err := records.Create(ctx, by, at, "invoices", map[string]any{"number": "A"}, "k1")
	if err != nil {
		t.Fatal(err)
	}
	if err := records.Delete(ctx, by, at, "invoices", first.ID, 1); err != nil {
		t.Fatal(err)
	}
	again, err := records.Create(ctx, by, at, "invoices", map[string]any{"number": "B"}, "k1")
	wantReason(t, err, "", KeyDeleted)
	if again.ID != 0 || again.Data != nil {
		t.Fatalf("the retry returned the deleted record: %+v", again)
	}
	if n := w.scalar(`SELECT count(*) FROM records`); n != 1 {
		t.Fatalf("%d records; want the tombstone only", n)
	}
	if other, err := records.Create(ctx, by, at, "invoices", map[string]any{"number": "C"}, "k2"); err != nil || other.Data["number"] != "C" {
		t.Fatalf("a new key after the refusal: %+v, %v", other, err)
	}
}

func TestRecordsThatReferToEachOtherAreRestoredOneByOne(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "tasks", decl(access.ScopeAll, map[string]Field{
		"name": {Type: String},
		"next": {Type: Ref},
	}))
	records := w.svc.Records()
	by := Actor{ID: w.alice, Via: ViaAPI}
	a := w.add(w.alice, at, "tasks", map[string]any{"name": "a"})
	b := w.add(w.alice, at, "tasks", map[string]any{"name": "b", "next": a.ID})
	if _, err := records.Update(ctx, by, at, "tasks", a.ID, 1, map[string]any{"next": b.ID}); err != nil {
		t.Fatal(err)
	}
	self := w.add(w.alice, at, "tasks", map[string]any{"name": "self"})
	if _, err := records.Update(ctx, by, at, "tasks", self.ID, 1, map[string]any{"next": self.ID}); err != nil {
		t.Fatal(err)
	}
	for _, d := range []struct{ id, version int64 }{{a.ID, 2}, {b.ID, 1}, {self.ID, 2}} {
		if err := records.Delete(ctx, by, at, "tasks", d.id, d.version); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range []struct{ id, version int64 }{{self.ID, 3}, {a.ID, 3}, {b.ID, 2}} {
		if back, err := records.Restore(ctx, by, at, "tasks", r.id, r.version); err != nil || back.DeletedAt != nil {
			t.Fatalf("restore of %d: %+v, %v", r.id, back, err)
		}
	}
}

func TestARestoreRefusesARefToARecordThatIsGone(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "tasks", decl(access.ScopeAll, map[string]Field{"next": {Type: Ref}}))
	w.collection(w.alice, at, "people", bills(access.ScopeOwn))
	records := w.svc.Records()
	by := Actor{ID: w.alice, Via: ViaAPI}
	target := w.add(w.alice, at, "tasks", map[string]any{})
	theirs := w.add(w.carol, at, "people", map[string]any{"number": "C"})
	gone := w.add(w.alice, at, "tasks", map[string]any{"next": target.ID})
	hidden := w.add(w.carol, at, "tasks", map[string]any{"next": theirs.ID})
	if err := records.Delete(ctx, by, at, "tasks", gone.ID, 1); err != nil {
		t.Fatal(err)
	}
	if err := records.Delete(ctx, by, at, "tasks", hidden.ID, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.Exec(`DELETE FROM records WHERE id = ?`, target.ID); err != nil {
		t.Fatal(err)
	}
	_, err := records.Restore(ctx, by, at, "tasks", gone.ID, 2)
	wantReason(t, err, "next", BadRef)
	_, err = records.Restore(ctx, by, at, "tasks", hidden.ID, 2)
	wantReason(t, err, "next", BadRef)
}

func TestARestoreReservesOnlyItsHistoryRow(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	q := quota.New(w.db, quota.Limits{}, nil)
	w.svc.WithQuota(q)
	w.collection(w.alice, at, "invoices", bills(access.ScopeAll))
	records := w.svc.Records()
	by := Actor{ID: w.alice, Via: ViaAPI}
	r := w.add(w.alice, at, "invoices", map[string]any{"number": "A"})
	before := w.scalar(`SELECT stored_bytes FROM record_collections WHERE NOT (app_id IS NOT NULL AND name = 'records')`)
	if err := records.Delete(ctx, by, at, "invoices", r.ID, 1); err != nil {
		t.Fatal(err)
	}
	row := w.scalar(`SELECT length(data) FROM records WHERE id = ?`, r.ID)
	if after := w.scalar(`SELECT stored_bytes FROM record_collections WHERE NOT (app_id IS NOT NULL AND name = 'records')`); after != before+row {
		t.Fatalf("a delete counted %d bytes; want its history row's %d", after-before, row)
	}
	used := w.scalar(`SELECT stored_bytes FROM record_collections WHERE NOT (app_id IS NOT NULL AND name = 'records')`)
	q.SetLimits(quota.Limits{Workspace: used + row})
	if _, err := records.Restore(ctx, by, at, "invoices", r.ID, 2); err != nil {
		t.Fatalf("a restore with room for its history row: %v", err)
	}
	if err := records.Delete(ctx, by, at, "invoices", r.ID, 3); err != nil {
		t.Fatalf("a delete at the limit: %v", err)
	}
	used = w.scalar(`SELECT stored_bytes FROM record_collections WHERE NOT (app_id IS NOT NULL AND name = 'records')`)
	q.SetLimits(quota.Limits{Workspace: used + row - 1})
	if _, err := records.Restore(ctx, by, at, "invoices", r.ID, 4); !errors.Is(err, quota.ErrExceeded) {
		t.Fatalf("a restore with no room for its history row: %v", err)
	}
}

func TestTheDeletedListPagesByTheListsOwnOrder(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "invoices", bills(access.ScopeAll))
	records := w.svc.Records()
	by := Actor{ID: w.alice, Via: ViaAPI}
	var all []string
	for _, n := range []string{"A", "B", "C"} {
		r := w.add(w.alice, at, "invoices", map[string]any{"number": n})
		if err := records.Delete(ctx, by, at, "invoices", r.ID, 1); err != nil {
			t.Fatal(err)
		}
	}
	w.add(w.alice, at, "invoices", map[string]any{"number": "live"})
	q := Query{Deleted: true, Limit: 2}
	for {
		p, err := w.list(w.alice, at, "invoices", q)
		if err != nil || p.Count != 3 {
			t.Fatalf("a page of the deleted list: %+v, %v", p, err)
		}
		all = append(all, numbers(p)...)
		if p.Next == "" {
			break
		}
		q.Cursor = p.Next
	}
	if strings.Join(all, ",") != "A,B,C" {
		t.Fatalf("the deleted list: %v", all)
	}
}

func TestAnExportLeavesTombstonesOut(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "invoices", bills(access.ScopeAll))
	gone := w.add(w.alice, at, "invoices", map[string]any{"number": "gone"})
	w.add(w.alice, at, "invoices", map[string]any{"number": "kept"})
	if err := w.svc.Records().Delete(ctx, Actor{ID: w.alice, Via: ViaAPI}, at, "invoices", gone.ID, 1); err != nil {
		t.Fatal(err)
	}
	out, err := w.svc.Export(ctx, w.alice, at.Space)
	if err != nil || len(out) != 1 || len(out[0].Records) != 1 || out[0].Records[0].Data["number"] != "kept" {
		t.Fatalf("the export: %+v, %v", out, err)
	}
}

type restoringMidway struct {
	*sql.DB
	restore func()
}

func (r *restoringMidway) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if r.restore != nil {
		r.restore()
		r.restore = nil
	}
	return r.DB.ExecContext(ctx, query, args...)
}

func TestThePurgeKeepsTheHistoryOfARecordRestoredSinceItWasPicked(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "invoices", bills(access.ScopeAll))
	records := w.svc.Records()
	by := Actor{ID: w.alice, Via: ViaAPI}
	r := w.add(w.alice, at, "invoices", map[string]any{"number": "A"})
	if err := records.Delete(ctx, by, at, "invoices", r.ID, 1); err != nil {
		t.Fatal(err)
	}
	q := &restoringMidway{DB: w.db, restore: func() {
		if _, err := w.db.Exec(`UPDATE records SET deleted_at = NULL WHERE id = ?`, r.ID); err != nil {
			t.Fatal(err)
		}
	}}
	n, err := PurgeDeleted(ctx, q, cutBefore("9999-01-01T00:00:00.000Z"), 10)
	if err != nil || n != 0 {
		t.Fatalf("purged %d, %v", n, err)
	}
	if h := w.scalar(`SELECT count(*) FROM record_history WHERE record_id = ?`, r.ID); h != 2 {
		t.Fatalf("the restored record kept %d history rows; want 2", h)
	}
}
