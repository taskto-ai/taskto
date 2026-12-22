package apps

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/legalholds"
	"taskto.ai/taskto/internal/retention"
	"taskto.ai/taskto/internal/serverkey"
)

func (w *world) holdSpace(s access.Space, generationShift int64) int64 {
	w.e.t.Helper()
	var id int64
	if err := w.e.db.QueryRow(`INSERT INTO legal_holds (workspace_id, kind, space_id, space_generation)
		SELECT workspace_id, 'space', id, generation + ? FROM spaces WHERE id = ? RETURNING id`, generationShift, s.ID).Scan(&id); err != nil {
		w.e.t.Fatal(err)
	}
	return id
}

func (w *world) holdSpaceSince(s access.Space, at time.Time) int64 {
	w.e.t.Helper()
	var id int64
	if err := w.e.db.QueryRow(`INSERT INTO legal_holds (workspace_id, kind, space_id, space_generation, created_at, placed_by)
		SELECT workspace_id, 'space', id, generation, ?, ? FROM spaces WHERE id = ? RETURNING id`, retention.Stamp(at), w.owner.id, s.ID).Scan(&id); err != nil {
		w.e.t.Fatal(err)
	}
	return id
}

func (w *world) releaseHold(id int64) {
	w.e.t.Helper()
	if _, err := w.e.db.Exec(`UPDATE legal_holds SET released_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now'), released_by = ? WHERE id = ?`, w.owner.id, id); err != nil {
		w.e.t.Fatal(err)
	}
}

func (w *world) deleteExpense(s access.Space, a App, note string) int64 {
	w.e.t.Helper()
	w.add(w.alice, s, a, note, "1")
	id, _ := w.idOf(w.alice, s, a, note)
	expect(w.e.t, w.act(w.alice, s, a, "delete_expense", map[string]any{"id": id}, nil), http.StatusOK)
	return id
}

func TestAHeldSpacesDeletedRecordsAreKeptAndAnotherSpacesGo(t *testing.T) {
	w := newWorld(t)
	held := w.shared
	free := w.e.createShared(w.owner, w.ws, "Sibling")
	w.e.addMember(w.owner, free, w.alice, access.RoleEditor)
	heldApp := w.editable(w.alice, held)
	freeApp := w.editable(w.alice, free)
	keptID := w.deleteExpense(held, heldApp, "held")
	goneID := w.deleteExpense(free, freeApp, "free")
	hold := w.holdSpace(held, 0)

	w.at(day(91))
	if n := w.purge(); n != 1 {
		t.Fatalf("purged %d, want only the unheld space's record", n)
	}
	if n := w.count(`SELECT count(*) FROM records WHERE id = ?`, keptID); n != 1 {
		t.Fatal("a held space's record was purged")
	}
	if n := w.count(`SELECT count(*) FROM record_history WHERE record_id = ?`, keptID); n == 0 {
		t.Fatal("a held record's history was purged")
	}
	if n := w.count(`SELECT count(*) FROM records WHERE id = ?`, goneID); n != 0 {
		t.Fatal("an unheld space's record remains")
	}

	w.releaseHold(hold)
	if n := w.purge(); n != 1 {
		t.Fatalf("after the release purged %d", n)
	}
	if n := w.count(`SELECT count(*) FROM records WHERE id = ?`, keptID); n != 0 {
		t.Fatal("a released hold still protects the record")
	}
}

func TestAHoldOnAnEarlierGenerationOfASpaceKeepsNothing(t *testing.T) {
	w := newWorld(t)
	s := w.shared
	a := w.editable(w.alice, s)
	id := w.deleteExpense(s, a, "lunch")
	w.holdSpace(s, -1)
	w.holdSpace(s, 1)
	w.at(day(91))
	if n := w.purge(); n != 1 {
		t.Fatalf("purged %d", n)
	}
	if n := w.count(`SELECT count(*) FROM records WHERE id = ?`, id); n != 0 {
		t.Fatal("a hold of another generation kept the record")
	}
}

func TestACountOfWhatASweepWouldRemoveLeavesOutAHeldSpace(t *testing.T) {
	w := newWorld(t)
	s := w.shared
	a := w.editable(w.alice, s)
	w.deleteExpense(s, a, "lunch")
	cutoff := time.Now().Add(day(1))
	n, err := CountDeletedBefore(context.Background(), w.e.db, cutBefore(cutoff))
	if err != nil || n != 1 {
		t.Fatalf("counted %d, %v", n, err)
	}
	w.holdSpace(s, 0)
	if n, err = CountDeletedBefore(context.Background(), w.e.db, cutBefore(cutoff)); err != nil || n != 0 {
		t.Fatalf("counted %d under a hold, %v", n, err)
	}
}

func TestAHeldRecordsPhotosSurviveThePurgeAndTheOrphanSweep(t *testing.T) {
	w := newWorld(t)
	s := w.shared
	a := w.createPhotos(w.alice, s, "Photos")
	id := w.upload(w.alice, s, a, "photos", testPNG(t, 40, 30), 4096)
	row := w.recordWith(w.alice, s, a, id)
	expect(t, w.alice.do(http.MethodPost, appPath(s, a.ID, "/actions"), ClientAction{
		Name: "remove_note", SurfaceID: SurfaceID(a.ID), Context: map[string]any{"id": row}}), http.StatusOK)
	hold := w.holdSpace(s, 0)
	stored := len(w.files(s, a))
	if stored == 0 {
		t.Fatal("no files were stored")
	}

	w.at(day(91))
	if n := w.purge(); n != 0 {
		t.Fatalf("purged %d under a hold", n)
	}
	if err := w.e.s.Sweep(context.Background(), time.Now().Add(AttachmentTTL+time.Hour)); err != nil {
		t.Fatal(err)
	}
	if n := w.count(`SELECT count(*) FROM app_attachments WHERE id = ?`, id); n != 1 {
		t.Fatal("the held record's attachment row was removed")
	}
	if got := w.files(s, a); len(got) != stored {
		t.Fatalf("files after the sweep: %v, want %d", got, stored)
	}

	w.releaseHold(hold)
	if n := w.purge(); n != 1 {
		t.Fatalf("after the release purged %d", n)
	}
	if err := w.e.s.Sweep(context.Background(), time.Now().Add(AttachmentTTL+time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := w.files(s, a); len(got) != 0 {
		t.Fatalf("files remain after the release: %v", got)
	}
}

func TestTheOrphanSweepLeavesAHeldSpacesUnknownFilesAlone(t *testing.T) {
	w := newWorld(t)
	s := w.shared
	a := w.createPhotos(w.alice, s, "Photos")
	filesRoot := filepath.Join(s.Dir(w.e.dataDir), filesDir)
	stray := filepath.Join(filesRoot, fmt.Sprint(a.ID), strings.Repeat("0", 32)+".thumb")
	gone := filepath.Join(filesRoot, "99999")
	goneFile := filepath.Join(gone, strings.Repeat("1", 32))
	if err := os.MkdirAll(filepath.Dir(stray), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stray, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(gone, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(goneFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	hold := w.holdSpace(s, 0)
	late := time.Now().Add(AttachmentTTL + time.Hour)
	if err := w.e.s.Sweep(context.Background(), late); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{stray, goneFile} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("a held space's file was removed: %v", err)
		}
	}

	w.releaseHold(hold)
	if err := w.e.s.Sweep(context.Background(), late); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{stray, goneFile} {
		if _, err := os.Stat(p); err == nil {
			t.Fatalf("%s remains after the release", p)
		}
	}
}

func TestTheFirstPurgeAfterAReleaseTakesOnlyWhatIsBeforeTheBoundAndEndsIt(t *testing.T) {
	w := newWorld(t)
	s := w.shared
	a := w.editable(w.alice, s)
	older := w.deleteExpense(s, a, "older")
	newer := w.deleteExpense(s, a, "newer")
	w.sql(`UPDATE records SET deleted_at = '2020-01-01T00:00:00.000Z' WHERE id = ?`, older)
	w.sql(`UPDATE records SET deleted_at = '2020-03-01T00:00:00.000Z' WHERE id = ?`, newer)
	hold := w.holdSpace(s, 0)
	w.releaseHold(hold)
	w.sql(`INSERT INTO legal_hold_releases (hold_id, workspace_id, as_of, deleted_before)
		SELECT id, workspace_id, released_at, '2020-02-01T00:00:00.000Z' FROM legal_holds WHERE id = ?`, hold)

	w.at(day(91))
	if n := w.purge(); n != 1 {
		t.Fatalf("the first purge removed %d, want only the record before the bound", n)
	}
	if w.count(`SELECT count(*) FROM records WHERE id = ?`, newer) != 1 || w.count(`SELECT count(*) FROM records WHERE id = ?`, older) != 0 {
		t.Fatal("the first purge didn't stop at the bound")
	}
	if w.count(`SELECT count(*) FROM legal_hold_releases WHERE ended_at IS NOT NULL`) != 1 {
		t.Fatal("a purge that ran to its end didn't end the release")
	}
	if n := w.purge(); n != 1 {
		t.Fatalf("the next purge removed %d", n)
	}
}

func TestAPurgeThatRanToItsEndLeavesAnAuditHoldsPendingReleaseUnended(t *testing.T) {
	w := newWorld(t)
	s := w.shared
	a := w.editable(w.alice, s)
	w.deleteExpense(s, a, "old")
	var audit, space int64
	if err := w.e.db.QueryRow(`INSERT INTO legal_holds (workspace_id, kind, range_from)
		SELECT workspace_id, 'audit_range', '2020-01-01T00:00:00.000Z' FROM spaces WHERE id = ? RETURNING id`, s.ID).Scan(&audit); err != nil {
		t.Fatal(err)
	}
	space = w.holdSpace(s, 0)
	for _, id := range []int64{audit, space} {
		w.releaseHold(id)
		w.sql(`INSERT INTO legal_hold_releases (hold_id, workspace_id, as_of, deleted_before)
			SELECT id, workspace_id, released_at, '2020-02-01T00:00:00.000Z' FROM legal_holds WHERE id = ?`, id)
	}

	w.at(day(91))
	w.purge()
	if w.count(`SELECT count(*) FROM legal_hold_releases WHERE hold_id = ? AND ended_at IS NOT NULL`, space) != 1 {
		t.Fatal("the purge didn't end the space hold's release")
	}
	if w.count(`SELECT count(*) FROM legal_hold_releases WHERE hold_id = ? AND ended_at IS NULL`, audit) != 1 {
		t.Fatal("a deleted-record purge ended an audit hold's release")
	}
}

func (w *world) sql(q string, args ...any) {
	w.e.t.Helper()
	if _, err := w.e.db.Exec(q, args...); err != nil {
		w.e.t.Fatal(err)
	}
}

type releasing struct {
	w   *world
	svc *legalholds.Service
	now time.Time
}

func (w *world) releasing(now time.Time) *releasing {
	w.e.t.Helper()
	key, err := serverkey.Load(w.e.t.TempDir())
	if err != nil {
		w.e.t.Fatal(err)
	}
	r := &releasing{w: w, now: now}
	policy := retention.Fixed(90 * day(1))
	r.svc = legalholds.New(w.e.db, legalholds.Sweeps{Key: key, Audit: policy, Apps: policy}).WithClock(func() time.Time { return r.now })
	return r
}

func (r *releasing) preview(holdID int64) legalholds.Receipt {
	r.w.e.t.Helper()
	p, err := r.svc.Preview(context.Background(), r.w.ws, r.w.owner.id, holdID)
	if err != nil {
		r.w.e.t.Fatal(err)
	}
	return p.Receipt
}

func (r *releasing) release(holdID int64, receipt legalholds.Receipt) {
	r.w.e.t.Helper()
	tx, err := r.w.e.db.Begin()
	if err != nil {
		r.w.e.t.Fatal(err)
	}
	if _, err := r.svc.ReleaseTx(context.Background(), tx, r.w.ws, r.w.owner.id, holdID, receipt.Shown(receipt.Counts)); err != nil {
		_ = tx.Rollback()
		r.w.e.t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		r.w.e.t.Fatal(err)
	}
}

func (w *world) sweepAt(at time.Time) int {
	w.e.t.Helper()
	w.e.s.clock = func() time.Time { return at }
	return w.purge()
}

func TestAReleasedSpaceHoldCountsAndBoundsWhatItsOwnShorterWindowLetsGo(t *testing.T) {
	w := newWorld(t)
	now := w.frozen()
	p := w.pair("Short")
	w.window(p.space, 30, now.Add(-200*day(1)), true)
	hold := w.holdSpaceSince(p.space, now.Add(-day(150)))
	w.deletedAt(p.app.ID, now.Add(-100*day(1)), 1)
	w.deletedAt(p.app.ID, now.Add(-60*day(1)), 3)
	w.deletedAt(p.app.ID, now.Add(-20*day(1)), 2)
	if n := w.sweepAt(now); n != 0 || w.left(p) != 6 {
		t.Fatalf("a held space lost %d records", n)
	}
	r := w.releasing(now)
	receipt := r.preview(hold)
	if receipt.Counts.DeletedRecords != 4 {
		t.Fatalf("the receipt counted %d deleted records, want the 4 older than the space's own window, not the 1 older than the server's", receipt.Counts.DeletedRecords)
	}
	r.release(hold, receipt)
	w.deletedAt(p.app.ID, now.Add(-30*day(1)+time.Hour), 5)

	if n := w.sweepAt(now.Add(2 * time.Hour)); n != 4 {
		t.Fatalf("the first sweep removed %d, want exactly the 4 the receipt counted, not the 5 that aged in after the release", n)
	}
	if w.left(p) != 7 || w.count(`SELECT count(*) FROM legal_hold_releases WHERE ended_at IS NOT NULL`) != 1 {
		t.Fatalf("%d records left, release ended: %d", w.left(p), w.count(`SELECT count(*) FROM legal_hold_releases WHERE ended_at IS NOT NULL`))
	}
	if n := w.sweepAt(now.Add(3 * time.Hour)); n != 5 || w.left(p) != 2 {
		t.Fatalf("the next sweep removed %d, %d left: it cuts at now", n, w.left(p))
	}
}

func TestAReleasedSpaceHoldWhoseWindowsFirstPassIsPendingBoundsThatPassAtTheConfirmedMoment(t *testing.T) {
	w := newWorld(t)
	now := w.frozen()
	p := w.pair("Short")
	confirmed := now.Add(-2 * day(1))
	w.window(p.space, 30, confirmed, false)
	hold := w.holdSpaceSince(p.space, now.Add(-day(5)))
	w.deletedAt(p.app.ID, confirmed.Add(-31*day(1)), 2)
	w.deletedAt(p.app.ID, confirmed.Add(-29*day(1)), 1)
	if n := w.sweepAt(now); n != 0 || w.passFinished(p.space) != 0 {
		t.Fatalf("a held space lost %d records and has %d finished passes", n, w.passFinished(p.space))
	}
	r := w.releasing(now)
	receipt := r.preview(hold)
	if receipt.Counts.DeletedRecords != 2 {
		t.Fatalf("the receipt counted %d deleted records, want the 2 older than the confirmed cutoff", receipt.Counts.DeletedRecords)
	}
	r.release(hold, receipt)
	if n := w.sweepAt(now.Add(time.Hour)); n != 2 || w.left(p) != 1 {
		t.Fatalf("the first pass removed %d, %d left", n, w.left(p))
	}
	if w.passFinished(p.space) != 1 || w.count(`SELECT count(*) FROM legal_hold_releases WHERE ended_at IS NOT NULL`) != 1 {
		t.Fatal("the pass that ran to its end left the window pending or the release unended")
	}
	if n := w.sweepAt(now.Add(2 * time.Hour)); n != 1 || w.left(p) != 0 {
		t.Fatalf("the next sweep removed %d, %d left", n, w.left(p))
	}
}
