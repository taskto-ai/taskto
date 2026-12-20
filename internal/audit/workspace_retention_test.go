package audit_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/retention"
)

const day = 24 * time.Hour

var sweepNow = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

func ago(d time.Duration) string { return retention.Stamp(sweepNow.Add(-d)) }

func windowOf(t *testing.T, d *sql.DB, ws int64, days int, changed time.Time, finished int) {
	t.Helper()
	exec(t, d, `INSERT INTO workspace_audit_retention (workspace_id, keep_days, version, updated_at) VALUES (?, ?, 1, ?)`, ws, days, retention.Stamp(changed))
	if finished > 0 {
		exec(t, d, `INSERT INTO workspace_audit_retention_passes (workspace_id, finished_version) VALUES (?, ?)`, ws, finished)
	}
}

func sweepWith(t *testing.T, d *sql.DB, server time.Duration, at time.Time) int64 {
	t.Helper()
	n, err := audit.Sweep(context.Background(), d, retention.Fixed(server), at)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestTheSweepAppliesTheShorterOfTheServersAndEachWorkspacesWindow(t *testing.T) {
	d := open(t)
	short := exec(t, d, `INSERT INTO workspaces (name) VALUES ('Short')`)
	plain := exec(t, d, `INSERT INTO workspaces (name) VALUES ('Plain')`)
	windowOf(t, d, short, 30, sweepNow.Add(-60*day), 1)
	shortOld := eventAt(t, d, short, ago(40*day))
	shortNew := eventAt(t, d, short, ago(20*day))
	plainMid := eventAt(t, d, plain, ago(40*day))
	plainOld := eventAt(t, d, plain, ago(100*day))
	noWorkspaceMid := exec(t, d, `INSERT INTO audit_events (at, action) VALUES (?, 'logout')`, ago(40*day))
	noWorkspaceOld := exec(t, d, `INSERT INTO audit_events (at, action) VALUES (?, 'logout')`, ago(100*day))

	if n := sweepWith(t, d, 90*day, sweepNow); n != 3 {
		t.Fatalf("swept %d, want the short workspace's old event and the two older than the server's 90 days", n)
	}
	left := remaining(t, d)
	for id, want := range map[int64]bool{shortOld: false, shortNew: true, plainMid: true, plainOld: false, noWorkspaceMid: true, noWorkspaceOld: false} {
		if left[id] != want {
			t.Fatalf("event %d kept = %v, want %v", id, left[id], want)
		}
	}
}

func TestWithTheServerKeepingForeverOnlyAWorkspaceWithAWindowLosesEvents(t *testing.T) {
	d := open(t)
	short := exec(t, d, `INSERT INTO workspaces (name) VALUES ('Short')`)
	plain := exec(t, d, `INSERT INTO workspaces (name) VALUES ('Plain')`)
	windowOf(t, d, short, 30, sweepNow.Add(-60*day), 1)
	shortOld := eventAt(t, d, short, ago(400*day))
	plainOld := eventAt(t, d, plain, ago(4000*day))
	noWorkspaceOld := exec(t, d, `INSERT INTO audit_events (at, action) VALUES (?, 'logout')`, ago(4000*day))
	if n := sweepWith(t, d, 0, sweepNow); n != 1 {
		t.Fatalf("swept %d, want only the short workspace's event", n)
	}
	if left := remaining(t, d); left[shortOld] || !left[plainOld] || !left[noWorkspaceOld] {
		t.Fatalf("left = %v", left)
	}
}

func TestAWindowThatIsNotShorterThanTheServersIsNotUsed(t *testing.T) {
	d := open(t)
	ws := exec(t, d, `INSERT INTO workspaces (name) VALUES ('Home')`)
	windowOf(t, d, ws, 120, sweepNow.Add(-200*day), 1)
	mid := eventAt(t, d, ws, ago(100*day))
	if n := sweepWith(t, d, 90*day, sweepNow); n != 1 || remaining(t, d)[mid] {
		t.Fatalf("swept %d: a longer window kept an event past the server's 90 days", n)
	}
	exec(t, d, `UPDATE workspace_audit_retention SET keep_days = NULL, version = 2, updated_by = NULL`)
	again := eventAt(t, d, ws, ago(100*day))
	if n := sweepWith(t, d, 90*day, sweepNow); n != 1 || remaining(t, d)[again] {
		t.Fatalf("swept %d after a clear", n)
	}
}

func TestTheFirstSweepAfterAWindowIsBoundedAtItsMomentAndOnlyAPassThatEndsReleasesTheBound(t *testing.T) {
	d := open(t)
	ws := exec(t, d, `INSERT INTO workspaces (name) VALUES ('Home')`)
	confirmed := sweepNow.Add(-10 * day)
	windowOf(t, d, ws, 30, confirmed, 0)
	counted := eventAt(t, d, ws, retention.Stamp(confirmed.Add(-31*day)))
	aged := eventAt(t, d, ws, retention.Stamp(confirmed.Add(-25*day)))
	fresh := eventAt(t, d, ws, ago(day))

	if n := sweepWith(t, d, 365*day, sweepNow); n != 1 {
		t.Fatalf("swept %d, want only the event older than the window at the moment it was confirmed", n)
	}
	if left := remaining(t, d); left[counted] || !left[aged] || !left[fresh] {
		t.Fatalf("left = %v", left)
	}
	if got := scalar(t, d, `SELECT finished_version FROM workspace_audit_retention_passes WHERE workspace_id = ?`, ws); got != 1 {
		t.Fatalf("finished version = %d", got)
	}
	if n := sweepWith(t, d, 365*day, sweepNow); n != 1 || remaining(t, d)[aged] {
		t.Fatalf("swept %d: the next sweep didn't take what aged past the bound", n)
	}
}

func scalar(t *testing.T, d *sql.DB, q string, args ...any) int64 {
	t.Helper()
	var v int64
	if err := d.QueryRow(q, args...).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestASweepThatStopsBeforeItsEndResumesWithTheSameBound(t *testing.T) {
	d := open(t)
	ws := exec(t, d, `INSERT INTO workspaces (name) VALUES ('Home')`)
	confirmed := sweepNow.Add(-10 * day)
	windowOf(t, d, ws, 30, confirmed, 0)
	if _, err := d.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 7000)
		INSERT INTO audit_events (at, workspace_id, action) SELECT ?, ?, 'logout' FROM n`, retention.Stamp(confirmed.Add(-40*day)), ws); err != nil {
		t.Fatal(err)
	}
	aged := eventAt(t, d, ws, retention.Stamp(confirmed.Add(-20*day)))

	calls := 0
	crashing := func(context.Context, retention.Querier) (retention.Decision, error) {
		calls++
		if calls == 2 {
			return retention.Decision{}, errors.New("the server stopped")
		}
		return retention.Decision{Keep: 365 * day}, nil
	}
	n, err := audit.Sweep(context.Background(), d, crashing, sweepNow)
	if err == nil || n != 5000 {
		t.Fatalf("swept %d, %v, want the first batch and the stop", n, err)
	}
	if scalar(t, d, `SELECT count(*) FROM workspace_audit_retention_passes`) != 0 {
		t.Fatal("a sweep that stopped ended the pass")
	}
	later := sweepNow.Add(5 * day)
	n, err = audit.Sweep(context.Background(), d, retention.Fixed(365*day), later)
	if err != nil || n != 2000 {
		t.Fatalf("swept %d, %v, want the 2000 left of the counted events", n, err)
	}
	if !remaining(t, d)[aged] {
		t.Fatal("the resumed sweep took an event that aged past the bound")
	}
	if got := scalar(t, d, `SELECT count(*) FROM workspace_audit_retention_passes`); got != 1 {
		t.Fatalf("%d pass rows after the sweep ran to its end", got)
	}
}

func TestAnAuditRangeHoldWinsOverAWorkspaceWindow(t *testing.T) {
	d := open(t)
	ws := exec(t, d, `INSERT INTO workspaces (name) VALUES ('Home')`)
	windowOf(t, d, ws, 30, sweepNow.Add(-60*day), 1)
	held := eventAt(t, d, ws, ago(50*day))
	free := eventAt(t, d, ws, ago(45*day))
	holdRange(t, d, ws, retention.Stamp(sweepNow.Add(-52*day)), retention.Stamp(sweepNow.Add(-48*day)))
	if n := sweepWith(t, d, 365*day, sweepNow); n != 1 {
		t.Fatalf("swept %d, want the one event outside the held range", n)
	}
	if left := remaining(t, d); !left[held] || left[free] {
		t.Fatalf("left = %v", left)
	}
}

func TestACountTakesTheWorkspacesEffectiveWindowsAndLeavesHeldEventsOut(t *testing.T) {
	d := open(t)
	short := exec(t, d, `INSERT INTO workspaces (name) VALUES ('Short')`)
	plain := exec(t, d, `INSERT INTO workspaces (name) VALUES ('Plain')`)
	windowOf(t, d, short, 30, sweepNow.Add(-60*day), 1)
	eventAt(t, d, short, ago(40*day))
	eventAt(t, d, short, ago(50*day))
	eventAt(t, d, plain, ago(40*day))
	eventAt(t, d, plain, ago(100*day))
	holdRange(t, d, short, retention.Stamp(sweepNow.Add(-55*day)), retention.Stamp(sweepNow.Add(-45*day)))

	windows, err := retention.WorkspaceWindows(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	cutoffs := retention.ResolveWorkspaces(retention.Decision{Keep: 90 * day}, windows, sweepNow)
	n, err := audit.CountExpired(context.Background(), d, cutoffs)
	if err != nil || n != 2 {
		t.Fatalf("count = %d, %v, want the short workspace's 40 day old event and the plain one's 100 day old event, not the held one", n, err)
	}
	if n, err := audit.CountExpired(context.Background(), d, retention.ResolveWorkspaces(retention.Decision{}, nil, sweepNow)); err != nil || n != 0 {
		t.Fatalf("count with nothing to remove = %d, %v", n, err)
	}
}
