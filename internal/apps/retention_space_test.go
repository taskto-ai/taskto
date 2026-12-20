package apps

import (
	"context"
	"errors"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/retention"
)

type pair struct {
	space access.Space
	app   App
}

func (w *world) pair(name string) pair {
	w.e.t.Helper()
	s := w.e.createShared(w.owner, w.ws, name)
	w.e.addMember(w.owner, s, w.alice, access.RoleEditor)
	return pair{space: s, app: w.editable(w.alice, s)}
}

func (w *world) window(s access.Space, days int, changed time.Time, finished bool) {
	w.e.t.Helper()
	if _, err := w.e.db.Exec(`INSERT INTO space_retention (space_id, workspace_id, space_generation, keep_days, version, updated_at)
		SELECT id, workspace_id, generation, ?, 1, ? FROM spaces WHERE id = ?`, days, retention.Stamp(changed), s.ID); err != nil {
		w.e.t.Fatal(err)
	}
	if !finished {
		return
	}
	if _, err := w.e.db.Exec(`INSERT INTO space_retention_passes (space_id, space_generation, finished_version) SELECT id, generation, 1 FROM spaces WHERE id = ?`, s.ID); err != nil {
		w.e.t.Fatal(err)
	}
}

func (w *world) left(p pair) int {
	w.e.t.Helper()
	return w.count(`SELECT count(*) FROM records r JOIN record_collections c ON c.id = r.collection_id WHERE c.app_id = ? AND r.deleted_at IS NOT NULL`, p.app.ID)
}

func (w *world) passFinished(s access.Space) int {
	w.e.t.Helper()
	return w.count(`SELECT count(*) FROM space_retention_passes WHERE space_id = ?`, s.ID)
}

func (w *world) frozen() time.Time {
	now := time.Now().UTC().Truncate(time.Millisecond)
	w.e.s.clock = func() time.Time { return now }
	return now
}

func TestASpacesShorterWindowRemovesExactlyItsOwnOlderDeletedRecords(t *testing.T) {
	w := newWorld(t)
	now := w.frozen()
	short, plain := w.pair("Short"), w.pair("Plain")
	w.deletedAt(short.app.ID, now.Add(-100*day(1)), 2)
	w.deletedAt(short.app.ID, now.Add(-40*day(1)), 3)
	w.deletedAt(short.app.ID, now.Add(-20*day(1)), 4)
	w.deletedAt(plain.app.ID, now.Add(-100*day(1)), 1)
	w.deletedAt(plain.app.ID, now.Add(-40*day(1)), 5)
	w.window(short.space, 30, now.Add(-day(5)), true)

	counted, err := CountDeletedBefore(context.Background(), w.e.db, w.cutoffs(90*day(1), now))
	if err != nil || counted != 6 {
		t.Fatalf("counted %d, %v: want the 5 of the short space and the 1 of the other", counted, err)
	}
	if n := w.purge(); n != 6 {
		t.Fatalf("removed %d, want 6", n)
	}
	if got := w.left(short); got != 4 {
		t.Fatalf("%d left in the space with the window, want only the 4 younger than it", got)
	}
	if got := w.left(plain); got != 5 {
		t.Fatalf("%d left in the other space, want the 5 the server's window keeps", got)
	}
}

func (w *world) cutoffs(server time.Duration, now time.Time) retention.Cutoffs {
	w.e.t.Helper()
	windows, err := retention.SpaceWindows(context.Background(), w.e.db)
	if err != nil {
		w.e.t.Fatal(err)
	}
	return retention.Resolve(retention.Decision{Keep: server}, windows, now)
}

func TestTheFirstSweepUnderASpacesNewWindowStopsAtTheMomentItWasConfirmed(t *testing.T) {
	w := newWorld(t)
	now := w.frozen()
	p := w.pair("Short")
	keep := 30 * day(1)
	confirmed := now.Add(-2 * day(1))
	w.deletedAt(p.app.ID, confirmed.Add(-keep-time.Millisecond), 1)
	w.deletedAt(p.app.ID, confirmed.Add(-keep), 1)
	w.deletedAt(p.app.ID, confirmed.Add(-keep+day(1)), 1)
	w.window(p.space, 30, confirmed, false)
	if n := w.purge(); n != 1 {
		t.Fatalf("the first sweep removed %d, want only what was older than the confirmed cutoff", n)
	}
	if w.passFinished(p.space) != 1 {
		t.Fatal("a sweep that ran to its end left the window pending")
	}
	if n := w.purge(); n != 2 || w.left(p) != 0 {
		t.Fatalf("the next sweep removed %d, %d left: it cuts at now", n, w.left(p))
	}
}

func TestASpacesSweepThatStoppedBeforeItsEndResumesWithTheSameBound(t *testing.T) {
	w := newWorld(t)
	now := w.frozen()
	p := w.pair("Short")
	keep := 30 * day(1)
	confirmed := now.Add(-2 * day(1))
	w.deletedAt(p.app.ID, confirmed.Add(-keep-day(1)), retentionBatch+10)
	w.deletedAt(p.app.ID, confirmed.Add(-keep+day(1)), 5)
	w.window(p.space, 30, confirmed, false)
	calls := 0
	w.e.s.WithRetentionPolicy(func(context.Context, retention.Querier) (retention.Decision, error) {
		if calls++; calls > 1 {
			return retention.Decision{}, errors.New("the server stopped")
		}
		return retention.Decision{Keep: 90 * day(1)}, nil
	})
	if n, err := w.e.s.PurgeDeleted(context.Background()); err == nil || n != retentionBatch {
		t.Fatalf("an interrupted sweep removed %d, %v", n, err)
	}
	if w.passFinished(p.space) != 0 {
		t.Fatal("a sweep that stopped before its end ended the window's first pass")
	}
	w.e.s.WithRetentionPolicy(retention.Fixed(90 * day(1)))
	if n := w.purge(); n != 10 {
		t.Fatalf("the resumed sweep removed %d, want the 10 left before the bound, not the 5 after it", n)
	}
	if w.passFinished(p.space) != 1 || w.left(p) != 5 {
		t.Fatalf("%d passes finished, %d records left", w.passFinished(p.space), w.left(p))
	}
}

func TestAHeldSpacesWindowRemovesNothingAndStaysInItsFirstPass(t *testing.T) {
	w := newWorld(t)
	now := w.frozen()
	held, free := w.pair("Held"), w.pair("Free")
	confirmed := now.Add(-2 * day(1))
	for _, p := range []pair{held, free} {
		w.deletedAt(p.app.ID, confirmed.Add(-31*day(1)), 2)
		w.deletedAt(p.app.ID, confirmed.Add(-29*day(1)), 1)
		w.window(p.space, 30, confirmed, false)
	}
	hold := w.holdSpace(held.space, 0)
	if n := w.purge(); n != 2 {
		t.Fatalf("removed %d, want only the free space's 2", n)
	}
	if w.left(held) != 3 || w.passFinished(held.space) != 0 || w.passFinished(free.space) != 1 {
		t.Fatalf("held space has %d records and %d passes, free space has %d passes", w.left(held), w.passFinished(held.space), w.passFinished(free.space))
	}
	w.releaseHold(hold)
	if n := w.purge(); n != 3 {
		t.Fatalf("after the release removed %d, want the held space's 2 older than the confirmed cutoff and the free space's one that aged in", n)
	}
	if w.left(held) != 1 || w.left(free) != 0 || w.passFinished(held.space) != 1 {
		t.Fatalf("%d and %d records left, %d passes", w.left(held), w.left(free), w.passFinished(held.space))
	}
}

func TestASpacesWindowStillAppliesWhenTheServerKeepsForEver(t *testing.T) {
	w := newWorld(t)
	now := w.frozen()
	short, plain := w.pair("Short"), w.pair("Plain")
	w.deletedAt(short.app.ID, now.Add(-40*day(1)), 2)
	w.deletedAt(short.app.ID, now.Add(-10*day(1)), 1)
	w.deletedAt(plain.app.ID, now.Add(-4000*day(1)), 3)
	w.window(short.space, 30, now.Add(-day(5)), true)
	w.e.s.WithRetentionPolicy(retention.Fixed(0))
	if n := w.purge(); n != 2 {
		t.Fatalf("removed %d, want the 2 of the space with a window", n)
	}
	if w.left(short) != 1 || w.left(plain) != 3 {
		t.Fatalf("%d and %d left", w.left(short), w.left(plain))
	}
}

func TestAWindowThatIsNotShorterThanTheServersIsNotApplied(t *testing.T) {
	w := newWorld(t)
	now := w.frozen()
	p := w.pair("Long")
	w.deletedAt(p.app.ID, now.Add(-40*day(1)), 2)
	w.deletedAt(p.app.ID, now.Add(-20*day(1)), 2)
	w.window(p.space, 60, now.Add(-day(5)), true)
	w.e.s.WithRetentionPolicy(retention.Fixed(30 * day(1)))
	if n := w.purge(); n != 2 || w.left(p) != 2 {
		t.Fatalf("removed %d, %d left: want the server's 30 days, not the space's 60", n, w.left(p))
	}
}
