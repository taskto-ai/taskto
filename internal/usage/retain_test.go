package usage

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"
)

func insertDay(t *testing.T, d *sql.DB, user *int64, workspace int64, day string, engine string) {
	t.Helper()
	var u any
	source := "embeddings"
	if user != nil {
		u = *user
		source = "cli"
	}
	if _, err := d.Exec(`INSERT INTO agent_usage_daily (user_id, workspace_id, day, source, engine, turns) VALUES (?, ?, ?, ?, ?, 1)`,
		u, workspace, day, source, engine); err != nil {
		t.Fatal(err)
	}
}

func rowCount(t *testing.T, d *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := d.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestSweepRemovesOnlyUsagePastRetentionForPeopleWhoRecordNothingMore(t *testing.T) {
	d := open(t)
	workspace := workspaceOf(t, d)
	idle, active := user(t, d, "idle@example.test"), user(t, d, "active@example.test")
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.FixedZone("west", -5*60*60))
	cutoff := now.UTC().AddDate(0, 0, -RetentionDays)
	older := cutoff.AddDate(0, 0, -1).Format("2006-01-02")
	boundary := cutoff.Format("2006-01-02")
	recent := now.UTC().Format("2006-01-02")

	insertDay(t, d, &idle, workspace, older, "claude")
	insertDay(t, d, &idle, workspace, recent, "claude")
	insertDay(t, d, &active, workspace, boundary, "claude")
	insertDay(t, d, nil, workspace, older, "embed")
	insertDay(t, d, nil, workspace, boundary, "embed")
	for _, turn := range []struct {
		user int64
		day  string
		id   string
	}{{idle, older, "old"}, {idle, boundary, "boundary"}, {active, recent, "new"}} {
		if _, err := d.Exec(`INSERT INTO agent_usage_turns (user_id, turn, day) VALUES (?, ?, ?)`, turn.user, turn.id, turn.day); err != nil {
			t.Fatal(err)
		}
	}

	n, err := Sweep(context.Background(), d, now)
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("removed = %d, want 3", n)
	}
	if got := rowCount(t, d, `SELECT count(*) FROM agent_usage_daily WHERE day < ?`, boundary); got != 0 {
		t.Fatalf("daily rows past retention = %d", got)
	}
	if got := rowCount(t, d, `SELECT count(*) FROM agent_usage_daily`); got != 3 {
		t.Fatalf("daily rows kept = %d, want 3", got)
	}
	if got := rowCount(t, d, `SELECT count(*) FROM agent_usage_turns`); got != 2 {
		t.Fatalf("counted turns kept = %d, want 2", got)
	}
	if got := rowCount(t, d, `SELECT count(*) FROM agent_usage_turns WHERE turn = 'old'`); got != 0 {
		t.Fatal("the turn past retention is still counted")
	}
}

func TestSweepWorksInBatchesAndStopsWhenItsContextEnds(t *testing.T) {
	d := open(t)
	workspace := workspaceOf(t, d)
	person := user(t, d, "one@example.test")
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	total := 2*pruneBatch + 300
	tx, err := d.Begin()
	if err != nil {
		t.Fatal(err)
	}
	start := now.AddDate(0, 0, -RetentionDays-total-1)
	for i := range total {
		day := start.AddDate(0, 0, i).Format("2006-01-02")
		if _, err := tx.Exec(`INSERT INTO agent_usage_daily (user_id, workspace_id, day, source, engine, turns) VALUES (?, ?, ?, 'cli', 'claude', 1)`,
			person, workspace, day); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO agent_usage_turns (user_id, turn, day) VALUES (?, ?, ?)`, person, fmt.Sprintf("turn-%d", i), day); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Sweep(cancelled, d, now); err == nil {
		t.Fatal("a sweep with an ended context did not stop")
	}
	if got := rowCount(t, d, `SELECT count(*) FROM agent_usage_daily`); got != total {
		t.Fatalf("daily rows after the stopped sweep = %d, want %d", got, total)
	}

	n, err := Sweep(context.Background(), d, now)
	if err != nil {
		t.Fatal(err)
	}
	if n != int64(2*total) {
		t.Fatalf("removed = %d, want %d", n, 2*total)
	}
	if got := rowCount(t, d, `SELECT count(*) FROM agent_usage_daily`) + rowCount(t, d, `SELECT count(*) FROM agent_usage_turns`); got != 0 {
		t.Fatalf("rows left = %d", got)
	}
}

func TestRetainReturnsWhenItsContextEnds(t *testing.T) {
	d := open(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		Retain(ctx, d, time.Hour)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Retain kept running after its context ended")
	}
}
