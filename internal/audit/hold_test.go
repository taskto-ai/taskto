package audit_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/retention"
)

func holdRange(t *testing.T, d *sql.DB, ws int64, from, to string) int64 {
	t.Helper()
	var end any
	if to != "" {
		end = to
	}
	return exec(t, d, `INSERT INTO legal_holds (workspace_id, kind, range_from, range_to) VALUES (?, 'audit_range', ?, ?)`, ws, from, end)
}

func eventAt(t *testing.T, d *sql.DB, ws int64, at string) int64 {
	t.Helper()
	return exec(t, d, `INSERT INTO audit_events (at, workspace_id, action) VALUES (?, ?, 'logout')`, at, ws)
}

func remaining(t *testing.T, d *sql.DB) map[int64]bool {
	t.Helper()
	rows, err := d.Query(`SELECT id FROM audit_events`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	left := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		left[id] = true
	}
	return left
}

func sweepAll(t *testing.T, d *sql.DB) int64 {
	t.Helper()
	n, err := audit.Sweep(context.Background(), d, retention.Fixed(time.Hour), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestAnAuditRangeHoldKeepsExactlyFromUpToButNotTo(t *testing.T) {
	d := open(t)
	ws := exec(t, d, `INSERT INTO workspaces (name) VALUES ('Home')`)
	before := eventAt(t, d, ws, "2020-01-01T23:59:59.999Z")
	atFrom := eventAt(t, d, ws, "2020-01-02T00:00:00.000Z")
	inside := eventAt(t, d, ws, "2020-01-03T12:00:00.000Z")
	justBeforeTo := eventAt(t, d, ws, "2020-01-04T23:59:59.999Z")
	atTo := eventAt(t, d, ws, "2020-01-05T00:00:00.000Z")
	after := eventAt(t, d, ws, "2020-01-06T00:00:00.000Z")
	holdRange(t, d, ws, "2020-01-02T00:00:00.000Z", "2020-01-05T00:00:00.000Z")

	if n := sweepAll(t, d); n != 3 {
		t.Fatalf("swept %d, want the three outside the range", n)
	}
	left := remaining(t, d)
	for id, want := range map[int64]bool{before: false, atFrom: true, inside: true, justBeforeTo: true, atTo: false, after: false} {
		if left[id] != want {
			t.Fatalf("event %d kept = %v, want %v", id, left[id], want)
		}
	}
}

func TestAnOpenEndedAuditRangeHoldKeepsEverythingFromItsStart(t *testing.T) {
	d := open(t)
	ws := exec(t, d, `INSERT INTO workspaces (name) VALUES ('Home')`)
	old := eventAt(t, d, ws, "2019-01-01T00:00:00.000Z")
	late := eventAt(t, d, ws, "2020-06-01T00:00:00.000Z")
	holdRange(t, d, ws, "2020-01-01T00:00:00.000Z", "")
	sweepAll(t, d)
	if left := remaining(t, d); left[old] || !left[late] {
		t.Fatalf("left = %v", left)
	}
}

func TestAnAuditRangeHoldCoversOnlyItsOwnWorkspace(t *testing.T) {
	d := open(t)
	held := exec(t, d, `INSERT INTO workspaces (name) VALUES ('Held')`)
	other := exec(t, d, `INSERT INTO workspaces (name) VALUES ('Other')`)
	keep := eventAt(t, d, held, "2020-01-03T00:00:00.000Z")
	drop := eventAt(t, d, other, "2020-01-03T00:00:00.000Z")
	serverWide := exec(t, d, `INSERT INTO audit_events (at, action) VALUES ('2020-01-03T00:00:00.000Z', 'logout')`)
	holdRange(t, d, held, "2020-01-01T00:00:00.000Z", "")
	sweepAll(t, d)
	if left := remaining(t, d); !left[keep] || left[drop] || left[serverWide] {
		t.Fatalf("left = %v", left)
	}
}

func TestAReleasedAuditRangeHoldLetsItsEventsGo(t *testing.T) {
	d := open(t)
	ws := exec(t, d, `INSERT INTO workspaces (name) VALUES ('Home')`)
	admin := exec(t, d, `INSERT INTO users (email, name, password_hash) VALUES ('a@example.com', 'A', 'x')`)
	id := eventAt(t, d, ws, "2020-01-03T00:00:00.000Z")
	hold := holdRange(t, d, ws, "2020-01-01T00:00:00.000Z", "")
	if n := sweepAll(t, d); n != 0 {
		t.Fatalf("swept %d under a hold", n)
	}
	if n, err := audit.CountBefore(context.Background(), d, time.Now()); err != nil || n != 0 {
		t.Fatalf("the count includes held events: %d, %v", n, err)
	}
	exec(t, d, `UPDATE legal_holds SET released_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now'), released_by = ? WHERE id = ?`, admin, hold)
	if n, err := audit.CountBefore(context.Background(), d, time.Now()); err != nil || n != 1 {
		t.Fatalf("the count after the release: %d, %v", n, err)
	}
	if n := sweepAll(t, d); n != 1 || remaining(t, d)[id] {
		t.Fatalf("swept %d after the release", n)
	}
}

func TestAHoldPlacedBetweenBatchesStopsTheNextBatch(t *testing.T) {
	d := open(t)
	ws := exec(t, d, `INSERT INTO workspaces (name) VALUES ('Home')`)
	if _, err := d.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 12000)
		INSERT INTO audit_events (at, workspace_id, action) SELECT '2020-01-03T00:00:00.000Z', ?, 'logout' FROM n`, ws); err != nil {
		t.Fatal(err)
	}
	calls := 0
	policy := func(ctx context.Context, q retention.Querier) (retention.Decision, error) {
		calls++
		if calls == 2 {
			if _, err := q.ExecContext(ctx, `INSERT INTO legal_holds (workspace_id, kind, range_from) VALUES (?, 'audit_range', '2020-01-01T00:00:00.000Z')`, ws); err != nil {
				return retention.Decision{}, err
			}
		}
		return retention.Decision{Keep: time.Hour}, nil
	}
	n, err := audit.Sweep(context.Background(), d, policy, time.Now())
	if err != nil || n != 5000 {
		t.Fatalf("swept %d, %v, want the first batch only", n, err)
	}
	if left := len(remaining(t, d)); left != 7000 {
		t.Fatalf("%d events left", left)
	}
}
