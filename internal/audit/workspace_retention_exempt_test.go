package audit_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/retention"
)

func expiredAt(t *testing.T, d *sql.DB, server time.Duration, at time.Time) int64 {
	t.Helper()
	windows, err := retention.WorkspaceWindows(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	n, err := audit.CountExpired(context.Background(), d, retention.ResolveWorkspaces(retention.Decision{Keep: server}, windows, at))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func namedEventAt(t *testing.T, d *sql.DB, ws int64, at, action string) int64 {
	t.Helper()
	return exec(t, d, `INSERT INTO audit_events (at, workspace_id, action) VALUES (?, ?, ?)`, at, ws, action)
}

func TestTheChangeOfAWindowAndEveryLegalHoldEventFollowTheServersRetentionNeverAWorkspacesWindow(t *testing.T) {
	d := open(t)
	ws := exec(t, d, `INSERT INTO workspaces (name) VALUES ('Short')`)
	windowOf(t, d, ws, 30, sweepNow.Add(-60*day), 1)
	exempt := map[string]int64{}
	for _, action := range []string{audit.AuditRetentionChanged, audit.LegalHoldPlaced, audit.LegalHoldReleased} {
		exempt[action] = namedEventAt(t, d, ws, ago(50*day), action)
	}
	exemptOld := namedEventAt(t, d, ws, ago(400*day), audit.AuditRetentionChanged)
	plain := eventAt(t, d, ws, ago(50*day))

	if got := expiredAt(t, d, 365*day, sweepNow); got != 2 {
		t.Fatalf("count = %d, want the plain event past the window and the exempt one past the server's 365 days", got)
	}
	if n := sweepWith(t, d, 365*day, sweepNow); n != 2 {
		t.Fatalf("swept %d, want what the count said", n)
	}
	left := remaining(t, d)
	if left[plain] || left[exemptOld] {
		t.Fatalf("left = %v", left)
	}
	for action, id := range exempt {
		if !left[id] {
			t.Fatalf("the window removed an event of %s", action)
		}
	}

	if got := expiredAt(t, d, 40*day, sweepNow); got != 3 {
		t.Fatalf("count = %d, want the three exempt events the server's 40 days reaches", got)
	}
	if n := sweepWith(t, d, 40*day, sweepNow); n != 3 || len(remaining(t, d)) != 0 {
		t.Fatalf("swept %d, left %v", n, remaining(t, d))
	}
}

func TestWithTheServerKeepingForeverNoWindowEverRemovesTheseEventsAndTheCountsAgree(t *testing.T) {
	d := open(t)
	ws := exec(t, d, `INSERT INTO workspaces (name) VALUES ('Short')`)
	windowOf(t, d, ws, 30, sweepNow.Add(-60*day), 1)
	for _, action := range []string{audit.AuditRetentionChanged, audit.LegalHoldPlaced, audit.LegalHoldReleased} {
		namedEventAt(t, d, ws, ago(4000*day), action)
	}
	plain := eventAt(t, d, ws, ago(50*day))
	if got := expiredAt(t, d, 0, sweepNow); got != 1 {
		t.Fatalf("count = %d, want the plain event", got)
	}
	if n := sweepWith(t, d, 0, sweepNow); n != 1 || remaining(t, d)[plain] || len(remaining(t, d)) != 3 {
		t.Fatalf("swept %d, left %v", n, remaining(t, d))
	}
	if got := expiredAt(t, d, 0, sweepNow); got != 0 {
		t.Fatalf("count after = %d", got)
	}
}

func TestAWorkspacePreviewCountsLeaveOutTheEventsItsWindowNeverTakes(t *testing.T) {
	d := open(t)
	ws := exec(t, d, `INSERT INTO workspaces (name) VALUES ('Home')`)
	namedEventAt(t, d, ws, ago(50*day), audit.AuditRetentionChanged)
	namedEventAt(t, d, ws, ago(50*day), audit.LegalHoldPlaced)
	eventAt(t, d, ws, ago(50*day))
	n, err := audit.CountWorkspaceBefore(context.Background(), d, ws, sweepNow.Add(-30*day))
	if err != nil || n != 1 {
		t.Fatalf("count = %d, %v, want the plain event only", n, err)
	}
}

func TestACountMatchesTheSweepAcrossManyWorkspacesAndWindows(t *testing.T) {
	d := open(t)
	exec(t, d, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 300)
		INSERT INTO workspaces (name) SELECT 'w' || i FROM n`)
	exec(t, d, `INSERT INTO workspace_audit_retention (workspace_id, keep_days, version, updated_at)
		SELECT id, 30, 1, ? FROM workspaces WHERE id % 3 = 0`, retention.Stamp(sweepNow.Add(-60*day)))
	exec(t, d, `INSERT INTO workspace_audit_retention_passes (workspace_id, finished_version) SELECT workspace_id, 1 FROM workspace_audit_retention`)
	exec(t, d, `INSERT INTO audit_events (at, workspace_id, action)
		SELECT strftime('%Y-%m-%dT%H:%M:%fZ', ?, '-' || a.days || ' days'), w.id, a.action FROM workspaces w, (
			SELECT 10 AS days, 'logout' AS action UNION ALL SELECT 50, 'logout' UNION ALL SELECT 100, 'logout' UNION ALL SELECT 400, 'logout'
			UNION ALL SELECT 50, 'audit_retention_changed' UNION ALL SELECT 400, 'audit_retention_changed'
			UNION ALL SELECT 50, 'legal_hold_placed' UNION ALL SELECT 400, 'legal_hold_released') a`, retention.Stamp(sweepNow))
	if scalar(t, d, `SELECT count(*) FROM audit_events`) != 2400 || scalar(t, d, `SELECT count(*) FROM workspace_audit_retention`) != 100 {
		t.Fatal("the fixture isn't what the test counts on")
	}

	want := int64(100*5 + 200*3)
	if got := expiredAt(t, d, 365*day, sweepNow); got != want {
		t.Fatalf("count = %d, want %d", got, want)
	}
	if n := sweepWith(t, d, 365*day, sweepNow); n != want {
		t.Fatalf("swept %d, want %d", n, want)
	}
	if got := scalar(t, d, `SELECT count(*) FROM audit_events WHERE action IN ('audit_retention_changed', 'legal_hold_placed') AND at > ?`, ago(100*day)); got != 600 {
		t.Fatalf("%d exempt events of the last 100 days left, want all 600", got)
	}
	if got := expiredAt(t, d, 365*day, sweepNow); got != 0 {
		t.Fatalf("count after the sweep = %d", got)
	}
}

func TestACountOfAWindowShortenedAfterAReleaseCountsWhatTheEndOfThePassFrees(t *testing.T) {
	d := open(t)
	ws := exec(t, d, `INSERT INTO workspaces (name) VALUES ('Home')`)
	admin := exec(t, d, `INSERT INTO users (email, name, password_hash) VALUES ('a@example.com', 'A', 'x')`)
	hold := holdRange(t, d, ws, "2020-01-01T00:00:00.000Z", "")
	at := time.Now().UTC().Add(time.Minute).Truncate(time.Millisecond)
	released := retention.Stamp(at)
	exec(t, d, `UPDATE legal_holds SET released_at = ?, released_by = ? WHERE id = ?`, released, admin, hold)
	exec(t, d, `INSERT INTO legal_hold_releases (hold_id, workspace_id, as_of, deleted_before) VALUES (?, ?, ?, ?)`,
		hold, ws, released, retention.Stamp(at.Add(-60*day)))
	held := eventAt(t, d, ws, retention.Stamp(at.Add(-50*day)))
	windowOf(t, d, ws, 30, at.Add(-70*day), 1)
	later := at.Add(time.Minute)

	if got := expiredAt(t, d, 365*day, later); got != 1 {
		t.Fatalf("count = %d, want the event the release holds only until the pass ends", got)
	}
	if n := sweepWith(t, d, 365*day, later); n != 0 || !remaining(t, d)[held] {
		t.Fatalf("swept %d: the release's first pass took what it still holds", n)
	}
	if n := sweepWith(t, d, 365*day, later); n != 1 || remaining(t, d)[held] {
		t.Fatalf("swept %d in the pass after the release ended", n)
	}
}
