package serversettings

import (
	"context"
	"errors"
	"testing"
	"time"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/retention"
)

func (w *world) auditLeft() int {
	return w.count(`SELECT count(*) FROM audit_events WHERE action = 'logout'`)
}

func (w *world) lowered(s *Service, changes ...Change) {
	w.t.Helper()
	if _, err := s.ApplyReceipts(context.Background(), w.op, changes, w.preview(s, changes...).Receipts); err != nil {
		w.t.Fatal(err)
	}
}

func TestTheFirstAuditSweepUnderAShorterRetentionRemovesOnlyWhatWasConfirmed(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	cutoff := savedAt.Add(-30 * day)
	w.auditEventsAt(cutoff.Add(-time.Millisecond), 2)
	w.auditEventsAt(cutoff, 1)
	w.lowered(s, Set("audit_retention", "30"))
	later := savedAt.Add(3 * day)
	w.auditEventsAt(later.Add(-30*day-time.Hour), 4)
	w.auditEventsAt(later.Add(-time.Hour), 1)

	n, err := audit.Sweep(ctx, w.db, s.Policy("audit_retention"), later)
	if err != nil || n != 2 {
		t.Fatalf("the first sweep removed %d, %v: want the 2 older than the confirmed cutoff, not the one at it or the 4 that aged in after", n, err)
	}
	if w.transitions() != 0 {
		t.Fatal("a sweep that ran to its end left its transition")
	}
	n, err = audit.Sweep(ctx, w.db, s.Policy("audit_retention"), later)
	if err != nil || n != 5 || w.auditLeft() != 1 {
		t.Fatalf("the next sweep removed %d, %d left, %v: it cuts at now", n, w.auditLeft(), err)
	}
}

func TestAConfirmedCountOfZeroRemovesNothingThatAgedInAfterwards(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	w.lowered(s, Set("audit_retention", "30"))
	later := savedAt.Add(2 * day)
	w.auditEventsAt(later.Add(-30*day-time.Hour), 3)
	if n, err := audit.Sweep(context.Background(), w.db, s.Policy("audit_retention"), later); err != nil || n != 0 {
		t.Fatalf("removed %d, %v", n, err)
	}
	if n, err := audit.Sweep(context.Background(), w.db, s.Policy("audit_retention"), later); err != nil || n != 3 {
		t.Fatalf("the sweep after it removed %d, %v", n, err)
	}
}

func TestASweepThatStoppedBeforeItsEndResumesWithTheSameBoundAfterARestart(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	old := savedAt.Add(-40 * day)
	w.exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 5010)
		INSERT INTO audit_events (at, action) SELECT ?, 'logout' FROM n`, retention.Stamp(old))
	w.lowered(s, Set("audit_retention", "30"))
	later := savedAt.Add(3 * day)
	w.auditEventsAt(later.Add(-30*day-time.Hour), 7)

	real := s.Policy("audit_retention")
	calls := 0
	n, err := audit.Sweep(ctx, w.db, func(c context.Context, q retention.Querier) (retention.Decision, error) {
		if calls++; calls > 1 {
			return retention.Decision{}, errors.New("the server stopped")
		}
		return real(c, q)
	}, later)
	if err == nil || n != 5000 {
		t.Fatalf("an interrupted sweep removed %d, %v", n, err)
	}
	if w.transitions() != 1 {
		t.Fatal("a sweep that stopped before its end ended its transition")
	}

	restarted := w.production(host(t, nil, nil))
	if n, err := audit.Sweep(ctx, w.db, restarted.Policy("audit_retention"), later); err != nil || n != 10 {
		t.Fatalf("the sweep after a restart removed %d, %v: want the 10 left before the bound, not the 7 after it", n, err)
	}
	if w.transitions() != 0 || w.auditLeft() != 7 {
		t.Fatalf("%d transitions, %d events left", w.transitions(), w.auditLeft())
	}
}

func TestANewLoweringReplacesTheTransitionOfAnEarlierOne(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	w.lowered(s, Set("audit_retention", "30"))
	w.lowered(s, Set("audit_retention", "7"))
	var revision int64
	if err := w.db.QueryRow(`SELECT revision FROM retention_transitions WHERE setting = 'audit_retention'`).Scan(&revision); err != nil || revision != 2 {
		t.Fatalf("revision %d, %v", revision, err)
	}
	if w.transitions() != 1 {
		t.Fatalf("%d transitions", w.transitions())
	}
}

func TestABatchWaitingForTheWriteLockSeesTheRetentionSavedMeanwhile(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	w.auditEventsAt(savedAt.Add(-400*day), 5)
	saving, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := saving.ExecContext(ctx, `INSERT INTO server_settings (name, value, updated_at) VALUES ('audit_retention', '3650', 'x')`); err != nil {
		t.Fatal(err)
	}
	done := make(chan int64, 1)
	go func() {
		n, _ := audit.Sweep(ctx, w.db, s.Policy("audit_retention"), savedAt)
		done <- n
	}()
	select {
	case n := <-done:
		t.Fatalf("a batch ran while a save held the write lock, and removed %d", n)
	case <-time.After(300 * time.Millisecond):
	}
	if err := saving.Commit(); err != nil {
		t.Fatal(err)
	}
	if n := <-done; n != 0 || w.auditLeft() != 5 {
		t.Fatalf("the batch behind the save removed %d events, %d left", n, w.auditLeft())
	}
}

func TestARetentionRaisedBetweenTwoBatchesStopsTheNextOne(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	w.exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 12000)
		INSERT INTO audit_events (at, action) SELECT ?, 'logout' FROM n`, retention.Stamp(savedAt.Add(-400*day)))
	real := s.Policy("audit_retention")
	calls := 0
	n, err := audit.Sweep(ctx, w.db, func(c context.Context, q retention.Querier) (retention.Decision, error) {
		if calls++; calls == 2 {
			if _, err := q.ExecContext(c, `INSERT INTO server_settings (name, value, updated_at) VALUES ('audit_retention', 'off', 'x')`); err != nil {
				return retention.Decision{}, err
			}
		}
		return real(c, q)
	}, savedAt)
	if err != nil || n != 5000 || w.auditLeft() != 7000 {
		t.Fatalf("removed %d, %d left, %v: the batch after the save must read it", n, w.auditLeft(), err)
	}
}

func TestAPinnedRetentionIsNeverSweptByASavedRow(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, []string{"-audit-retention", "off"}, nil))
	w.exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('audit_retention', '1', 'x')`)
	w.auditEventsAt(savedAt.Add(-400*day), 3)
	if n, err := audit.Sweep(context.Background(), w.db, s.Policy("audit_retention"), savedAt); err != nil || n != 0 {
		t.Fatalf("the sweep removed %d under a saved row the host pins over, %v", n, err)
	}
}

func TestAPassSampledBeforeTheSaveDoesNotEndTheTransitionItNeverReached(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	w.lowered(s, Set("audit_retention", "30"))
	confirmed := savedAt.Add(-30 * day)
	w.auditEventsAt(confirmed.Add(-time.Millisecond), 1)

	if n, err := audit.Sweep(ctx, w.db, s.Policy("audit_retention"), savedAt.Add(-time.Second)); err != nil || n != 0 {
		t.Fatalf("a pass sampled before the save removed %d, %v", n, err)
	}
	if w.transitions() != 1 {
		t.Fatal("a pass that stopped short of the confirmed cutoff ended the transition")
	}
	if n, err := audit.Sweep(ctx, w.db, s.Policy("audit_retention"), savedAt.Add(time.Hour)); err != nil || n != 1 {
		t.Fatalf("the pass that reached the confirmed cutoff removed %d, %v", n, err)
	}
	if w.transitions() != 0 {
		t.Fatal("a pass that reached the confirmed cutoff left its transition")
	}
}

func TestAFiniteHostPinSweepsAtItsOwnCutoffNotTheScreensOldTransition(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	w.lowered(s, Set("audit_retention", "30"))
	later := savedAt.Add(10 * day)
	w.auditEventsAt(later.Add(-370*day), 1)

	pinned := w.production(host(t, []string{"-audit-retention", "365"}, nil))
	if n, err := audit.Sweep(context.Background(), w.db, pinned.Policy("audit_retention"), later); err != nil || n != 1 {
		t.Fatalf("the sweep under the host's 365 days removed %d, %v: want the event older than 365 days", n, err)
	}
}
