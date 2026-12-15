package recordstore

import (
	"context"
	"errors"
	"testing"

	"taskto.ai/taskto/internal/access"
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
	if n, err := CountDeletedBefore(ctx, w.db, "2026-06-01T00:00:00.000Z"); err != nil || n != 2 {
		t.Fatalf("counted %d, %v", n, err)
	}
	if n, err := PurgeDeleted(ctx, w.db, "2026-06-01T00:00:00.000Z", 1); err != nil || n != 1 {
		t.Fatalf("a batch of one removed %d, %v", n, err)
	}
	if n, err := PurgeDeleted(ctx, w.db, "2026-06-01T00:00:00.000Z", 10); err != nil || n != 1 {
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
	if got := w.scalar(`SELECT stored_bytes FROM record_collections`); got != want {
		t.Fatalf("stored bytes after the sweep: %d; want %d", got, want)
	}
}
