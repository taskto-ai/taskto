package removals_test

import (
	"testing"

	"taskto.ai/taskto/internal/removals"
)

func TestACopyIsCheckedAgainstTheDatabaseItGoesWith(t *testing.T) {
	w := newWorld(t)
	before := read(t, w.logDir)
	if err := removals.CheckCopy(w.ctx, w.db, before); err != nil {
		t.Fatalf("a new server's log: %v", err)
	}
	snap := openCopy(t, w.snapshot())
	w.removeEveryone()
	now := read(t, w.logDir)
	for _, d := range []struct {
		name string
		err  error
	}{
		{"the live database", removals.CheckCopy(w.ctx, w.db, now)},
		{"a snapshot from before the removals", removals.CheckCopy(w.ctx, snap, now)},
	} {
		if d.err != nil {
			t.Errorf("%s: %v", d.name, d.err)
		}
	}
	other := now
	other.Installation = "fedcba9876543210fedcba9876543210"
	short := now
	short.Since = now.Last() + 1
	for want, c := range map[removals.Problem]removals.Contents{
		removals.ProblemBehind:            before,
		removals.ProblemOtherInstallation: other,
		removals.ProblemTooShort:          short,
	} {
		if p, _ := removals.ProblemOf(removals.CheckCopy(w.ctx, w.db, c)); p != want {
			t.Errorf("checked as %q, want %s", p, want)
		}
	}
}

func TestARemovalStillWaitingForTheLogIsNotALogTheServerDoesNotWrite(t *testing.T) {
	w := newWorld(t)
	before := read(t, w.logDir)
	snap := openCopy(t, w.snapshot())
	if _, err := snap.Exec(`DELETE FROM memberships WHERE user_id = ?`, w.bob); err != nil {
		t.Fatal(err)
	}
	if scalar(t, snap, `SELECT count(*) FROM removals_outbox`) == 0 {
		t.Fatal("the removal isn't waiting in the outbox")
	}
	if err := removals.CheckCopy(w.ctx, snap, before); err != nil {
		t.Fatalf("a removal that waits for the next flush: %v", err)
	}
	w.removeEveryone()
	stale := openCopy(t, w.snapshot())
	if _, err := stale.Exec(`UPDATE users SET disabled_at = NULL`); err != nil {
		t.Fatal(err)
	}
	if _, err := stale.Exec(`UPDATE users SET disabled_at = '2026-12-01T00:00:00.000Z' WHERE id = ?`, w.bob); err != nil {
		t.Fatal(err)
	}
	if scalar(t, stale, `SELECT count(*) FROM removals_outbox`) == 0 {
		t.Fatal("the second removal isn't waiting in the outbox")
	}
	if p, _ := removals.ProblemOf(removals.CheckCopy(w.ctx, stale, before)); p != removals.ProblemBehind {
		t.Fatalf("a log far behind, with one removal waiting = %q, want %s", p, removals.ProblemBehind)
	}
}
