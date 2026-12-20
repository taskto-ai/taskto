package apps

import (
	"context"
	"errors"
	"testing"
	"time"

	"taskto.ai/taskto/internal/retention"
)

func (w *world) deletedAt(app int64, at time.Time, n int) {
	w.e.t.Helper()
	for i := 0; i < n; i++ {
		if err := insertAppRecord(w.e.db, app, `{}`, w.alice.id, nil, retention.Stamp(at)); err != nil {
			w.e.t.Fatal(err)
		}
	}
}

func (w *world) deletedLeft() int {
	w.e.t.Helper()
	return w.count(`SELECT count(*) FROM records WHERE collection_id IN (SELECT id FROM record_collections WHERE app_id IS NOT NULL AND name = 'records') AND deleted_at IS NOT NULL`)
}

func (w *world) transitions() int {
	w.e.t.Helper()
	return w.count(`SELECT count(*) FROM retention_transitions`)
}

func (w *world) storedPolicy(setting string, keep time.Duration) retention.Policy {
	return func(ctx context.Context, q retention.Querier) (retention.Decision, error) {
		asOf, revision, err := retention.Pending(ctx, q, setting)
		return retention.Decision{Setting: setting, Keep: keep, AsOf: asOf, Revision: revision}, err
	}
}

func TestTheCountOfDeletedRecordsIncludesARecordWhoseEffectWaits(t *testing.T) {
	w := newWorld(t)
	a := w.editable(w.alice, w.shared)
	base := time.Now()
	w.deletedAt(a.ID, base.Add(-40*day(1)), 2)
	w.deletedAt(a.ID, base.Add(-10*day(1)), 1)
	if err := insertAppRecord(w.e.db, a.ID, `{}`, w.alice.id, nil, retention.Stamp(base.Add(-40*day(1)))); err != nil {
		t.Fatal(err)
	}
	row := int64(w.count(`SELECT max(id) FROM records`))
	op, err := w.e.db.Exec(`INSERT INTO app_operations (app_id, user_id, operation, action, request_hash, record_id) VALUES (?, ?, 'op-count-0001', 'add_expense', 'x', ?)`,
		a.ID, w.alice.id, row)
	if err != nil {
		t.Fatal(err)
	}
	opID, _ := op.LastInsertId()
	if _, err := w.e.db.Exec(`INSERT INTO app_effects (app_id, operation_id, position, kind, record_id, record_revision, user_id, action_kind, payload, state, next_attempt_at)
		VALUES (?, ?, 0, 'create_card', ?, 1, ?, 'insert', '{}', 'pending', '2999-01-01T00:00:00.000Z')`, a.ID, opID, row, w.alice.id); err != nil {
		t.Fatal(err)
	}
	n, err := CountDeletedBefore(context.Background(), w.e.db, retention.Before(base.Add(-30*day(1))))
	if err != nil || n != 3 {
		t.Fatalf("counted %d, %v: want the 3 deleted before the cutoff, the one whose effect waits included", n, err)
	}
	if n, _ := CountDeletedBefore(context.Background(), w.e.db, retention.Before(base.Add(-40*day(1)-time.Second))); n != 0 {
		t.Fatalf("counted %d records deleted at the cutoff or later", n)
	}
}

func TestTheFirstSweepUnderAShorterRetentionStopsAtTheMomentItWasConfirmed(t *testing.T) {
	w := newWorld(t)
	a := w.editable(w.alice, w.shared)
	now := time.Now().UTC().Truncate(time.Millisecond)
	w.e.s.clock = func() time.Time { return now }
	keep := 30 * day(1)
	asOf := now.Add(-2 * day(1))
	w.deletedAt(a.ID, asOf.Add(-keep-time.Millisecond), 1)
	w.deletedAt(a.ID, asOf.Add(-keep), 1)
	w.deletedAt(a.ID, asOf.Add(-keep+day(1)), 1)
	w.e.s.WithRetentionPolicy(w.storedPolicy("app_deleted_retention", keep))
	if err := retention.Record(context.Background(), w.e.db, "app_deleted_retention", asOf); err != nil {
		t.Fatal(err)
	}
	if n := w.purge(); n != 1 {
		t.Fatalf("the first sweep removed %d, want only what was older than the confirmed cutoff (the record exactly at it stays)", n)
	}
	if w.transitions() != 0 {
		t.Fatal("a sweep that ran to its end left its transition")
	}
	if n := w.purge(); n != 2 || w.deletedLeft() != 0 {
		t.Fatalf("the next sweep removed %d, %d left: it cuts at now", n, w.deletedLeft())
	}
}

func TestASweepThatDidNotRunToItsEndKeepsItsBoundForTheNext(t *testing.T) {
	w := newWorld(t)
	a := w.editable(w.alice, w.shared)
	now := time.Now().UTC().Truncate(time.Millisecond)
	w.e.s.clock = func() time.Time { return now }
	keep := 30 * day(1)
	asOf := now.Add(-2 * day(1))
	w.deletedAt(a.ID, asOf.Add(-keep-day(1)), retentionBatch+10)
	w.deletedAt(a.ID, asOf.Add(-keep+day(1)), 5)
	if err := retention.Record(context.Background(), w.e.db, "app_deleted_retention", asOf); err != nil {
		t.Fatal(err)
	}
	stored := w.storedPolicy("app_deleted_retention", keep)
	calls := 0
	w.e.s.WithRetentionPolicy(func(c context.Context, q retention.Querier) (retention.Decision, error) {
		if calls++; calls > 1 {
			return retention.Decision{}, errors.New("the server stopped")
		}
		return stored(c, q)
	})
	if n, err := w.e.s.PurgeDeleted(context.Background()); err == nil || n != retentionBatch {
		t.Fatalf("an interrupted sweep removed %d, %v", n, err)
	}
	if w.transitions() != 1 {
		t.Fatal("a sweep that stopped before its end ended its transition")
	}
	w.e.s.WithRetentionPolicy(stored)
	if n := w.purge(); n != 10 {
		t.Fatalf("the resumed sweep removed %d, want the 10 left before the bound, not the 5 after it", n)
	}
	if w.transitions() != 0 || w.deletedLeft() != 5 {
		t.Fatalf("%d transitions, %d deleted records left", w.transitions(), w.deletedLeft())
	}
}

func TestARetentionRaisedBetweenBatchesStopsTheNextBatch(t *testing.T) {
	w := newWorld(t)
	a := w.editable(w.alice, w.shared)
	now := time.Now().UTC()
	w.e.s.clock = func() time.Time { return now }
	w.deletedAt(a.ID, now.Add(-100*day(1)), 3*retentionBatch)
	calls := 0
	w.e.s.WithRetentionPolicy(func(context.Context, retention.Querier) (retention.Decision, error) {
		calls++
		if calls > 1 {
			return retention.Decision{}, nil
		}
		return retention.Decision{Keep: 30 * day(1)}, nil
	})
	if n := w.purge(); n != retentionBatch {
		t.Fatalf("removed %d, want one batch: the next one read the raised retention", n)
	}
	if left := w.deletedLeft(); left != 2*retentionBatch {
		t.Fatalf("%d left", left)
	}
}

func TestAPassSampledBeforeTheSaveDoesNotEndTheTransitionItNeverReached(t *testing.T) {
	w := newWorld(t)
	a := w.editable(w.alice, w.shared)
	now := time.Now().UTC().Truncate(time.Millisecond)
	keep := 30 * day(1)
	asOf := now.Add(-2 * day(1))
	w.deletedAt(a.ID, asOf.Add(-keep-time.Millisecond), 1)
	w.e.s.WithRetentionPolicy(w.storedPolicy("app_deleted_retention", keep))
	if err := retention.Record(context.Background(), w.e.db, "app_deleted_retention", asOf); err != nil {
		t.Fatal(err)
	}
	w.e.s.clock = func() time.Time { return asOf.Add(-time.Second) }
	if n := w.purge(); n != 0 {
		t.Fatalf("a pass sampled before the save removed %d", n)
	}
	if w.transitions() != 1 {
		t.Fatal("a pass that stopped short of the confirmed cutoff ended the transition")
	}
	w.e.s.clock = func() time.Time { return now }
	if n := w.purge(); n != 1 || w.transitions() != 0 {
		t.Fatalf("the pass that reached the confirmed cutoff removed %d, %d transitions left", n, w.transitions())
	}
}

func (w *world) storeTombstones(name string, at time.Time, n int) {
	w.e.t.Helper()
	var col int64
	if err := w.e.db.QueryRow(`INSERT INTO record_collections (space_id, space_generation, name, version, declaration)
		VALUES (?, ?, ?, 1, '{"fields":{},"scope":"all"}') RETURNING id`, w.shared.ID, w.shared.Generation, name).Scan(&col); err != nil {
		w.e.t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		var id int64
		if err := w.e.db.QueryRow(`INSERT INTO records (collection_id, data, declared, created_by, deleted_at) VALUES (?, '{}', 1, ?, ?) RETURNING id`,
			col, w.alice.id, retention.Stamp(at)).Scan(&id); err != nil {
			w.e.t.Fatal(err)
		}
		if _, err := w.e.db.Exec(`INSERT INTO record_history (record_id, collection_id, op, data, version, via) VALUES (?, ?, 'delete', '{}', 2, 'app')`, id, col); err != nil {
			w.e.t.Fatal(err)
		}
	}
}

func TestTheSweepRemovesTheRecordStoresTombstonesInTheSamePass(t *testing.T) {
	w := newWorld(t)
	a := w.editable(w.alice, w.shared)
	now := time.Now().UTC().Truncate(time.Millisecond)
	w.e.s.clock = func() time.Time { return now }
	keep := 30 * day(1)
	asOf := now.Add(-2 * day(1))
	w.deletedAt(a.ID, asOf.Add(-keep-day(1)), retentionBatch-3)
	w.storeTombstones("older", asOf.Add(-keep-day(1)), 10)
	w.storeTombstones("newer", asOf.Add(-keep+day(1)), 2)
	if n, err := CountDeletedBefore(context.Background(), w.e.db, retention.Before(asOf.Add(-keep))); err != nil || n != retentionBatch+7 {
		t.Fatalf("counted %d, %v: want the apps' and the store's deleted records", n, err)
	}
	if err := retention.Record(context.Background(), w.e.db, "app_deleted_retention", asOf); err != nil {
		t.Fatal(err)
	}
	stored := w.storedPolicy("app_deleted_retention", keep)
	calls := 0
	w.e.s.WithRetentionPolicy(func(c context.Context, q retention.Querier) (retention.Decision, error) {
		if calls++; calls > 1 {
			return retention.Decision{}, errors.New("the server stopped")
		}
		return stored(c, q)
	})
	if n, err := w.e.s.PurgeDeleted(context.Background()); err == nil || n != retentionBatch {
		t.Fatalf("an interrupted sweep removed %d, %v: want one full batch of both", n, err)
	}
	if w.transitions() != 1 {
		t.Fatal("a sweep that left store tombstones before its bound ended its transition")
	}
	w.e.s.WithRetentionPolicy(stored)
	if n := w.purge(); n != 7 || w.transitions() != 0 {
		t.Fatalf("the resumed sweep removed %d with %d transitions left", n, w.transitions())
	}
	if n := w.count(`SELECT count(*) FROM records r JOIN record_collections c ON c.id = r.collection_id WHERE c.app_id IS NULL`); n != 2 {
		t.Fatalf("%d store records left, want the 2 after the bound", n)
	}
	if n := w.count(`SELECT count(*) FROM record_history h JOIN record_collections c ON c.id = h.collection_id WHERE c.app_id IS NULL`); n != 2 {
		t.Fatalf("%d store history rows left", n)
	}
}
