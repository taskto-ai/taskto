package recordstore

import (
	"context"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/retention"
)

func (w *world) deletedAgo(at Place, name string, now time.Time, age time.Duration) int64 {
	w.t.Helper()
	id := w.deletedRecord(at, name, "1")
	w.exec(`UPDATE records SET deleted_at = ? WHERE id = ?`, retention.Stamp(now.Add(-age)), id)
	return id
}

func TestASpacesWindowRemovesOnlyItsOwnOlderDeletedCollectionRecords(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	day := 24 * time.Hour
	sibling := w.scalar(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Sibling') RETURNING id`, w.ws)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, sibling, w.alice)
	short, plain := w.at(w.shared, 0), w.at(sibling, 0)
	w.collection(w.alice, short, "bills", bills(access.ScopeAll))
	w.collection(w.alice, plain, "bills", bills(access.ScopeAll))
	oldShort := w.deletedAgo(short, "bills", now, 40*day)
	youngShort := w.deletedAgo(short, "bills", now, 20*day)
	oldPlain := w.deletedAgo(plain, "bills", now, 40*day)
	goneEverywhere := w.deletedAgo(plain, "bills", now, 100*day)
	w.exec(`INSERT INTO space_retention (space_id, workspace_id, space_generation, keep_days, version, updated_at)
		SELECT id, workspace_id, generation, 30, 1, ? FROM spaces WHERE id = ?`, retention.Stamp(now.Add(-5*day)), w.shared)
	w.exec(`INSERT INTO space_retention_passes (space_id, space_generation, finished_version) SELECT id, generation, 1 FROM spaces WHERE id = ?`, w.shared)

	windows, err := retention.SpaceWindows(ctx, w.db)
	if err != nil {
		t.Fatal(err)
	}
	cutoffs := retention.Resolve(retention.Decision{Keep: 90 * day}, windows, now)
	if n, err := CountDeletedBefore(ctx, w.db, cutoffs); err != nil || n != 2 {
		t.Fatalf("counted %d, %v: want the old one of the space with the window and the 100-day one of the other", n, err)
	}
	if n, err := PurgeDeleted(ctx, w.db, cutoffs, 10); err != nil || n != 2 {
		t.Fatalf("purged %d, %v", n, err)
	}
	for id, want := range map[int64]int64{oldShort: 0, goneEverywhere: 0, youngShort: 1, oldPlain: 1} {
		if got := w.scalar(`SELECT count(*) FROM records WHERE id = ?`, id); got != want {
			t.Fatalf("record %d: %d rows, want %d", id, got, want)
		}
	}
	if got := w.scalar(`SELECT count(*) FROM record_history WHERE record_id IN (?, ?)`, oldShort, goneEverywhere); got != 0 {
		t.Fatalf("%d history rows of the removed records are left", got)
	}
	if got := w.scalar(`SELECT count(*) FROM record_history WHERE record_id IN (?, ?)`, youngShort, oldPlain); got == 0 {
		t.Fatal("the history of the kept records went")
	}
}
