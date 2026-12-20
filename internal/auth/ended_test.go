package auth

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"
)

func countRows(t *testing.T, d *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := d.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func insertInvite(t *testing.T, d *sql.DB, ws int64, name string, expires time.Time, accepted *time.Time) {
	t.Helper()
	var acc any
	if accepted != nil {
		acc = stamp(*accepted)
	}
	if _, err := d.Exec(`INSERT INTO invites (workspace_id, token_hash, email, role, created_at, expires_at, accepted_at)
		VALUES (?, ?, ?, 'member', ?, ?, ?)`, ws, "hash-"+name, name+"@example.com", stamp(expires.Add(-time.Hour)), stamp(expires), acc); err != nil {
		t.Fatal(err)
	}
}

func TestSweepEndedRemovesOnlyInvitesAndResetsThatEndedPastTheirWindow(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	user := e.userID(owner)
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	past := now.Add(-EndedRetention - time.Hour)
	within := now.Add(-EndedRetention + time.Hour)

	insertInvite(t, e.db, ws, "expired-old", past, nil)
	insertInvite(t, e.db, ws, "expired-recent", within, nil)
	insertInvite(t, e.db, ws, "pending", now.Add(time.Hour), nil)
	acceptedOld := past
	insertInvite(t, e.db, ws, "accepted-old", now.Add(24*time.Hour), &acceptedOld)
	acceptedRecent := within
	insertInvite(t, e.db, ws, "accepted-recent", now.Add(24*time.Hour), &acceptedRecent)

	for i, expires := range []time.Time{past, within, now.Add(time.Hour)} {
		if _, err := e.db.Exec(`INSERT INTO password_resets (user_id, token_hash, created_at, expires_at) VALUES (?, ?, ?, ?)`,
			user, fmt.Sprintf("reset-%d", i), stamp(expires.Add(-time.Hour)), stamp(expires)); err != nil {
			t.Fatal(err)
		}
	}

	n, err := SweepEnded(context.Background(), e.db, now)
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("removed = %d, want 3", n)
	}
	var kept []string
	rows, err := e.db.Query(`SELECT email FROM invites WHERE workspace_id = ? ORDER BY id`, ws)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var email string
		if err := rows.Scan(&email); err != nil {
			t.Fatal(err)
		}
		kept = append(kept, email)
	}
	want := []string{"expired-recent@example.com", "pending@example.com", "accepted-recent@example.com"}
	if fmt.Sprint(kept) != fmt.Sprint(want) {
		t.Fatalf("invites kept = %v, want %v", kept, want)
	}
	if got := countRows(t, e.db, `SELECT count(*) FROM password_resets WHERE user_id = ?`, user); got != 2 {
		t.Fatalf("reset links kept = %d, want 2", got)
	}
	if got := countRows(t, e.db, `SELECT count(*) FROM password_resets WHERE token_hash = 'reset-0'`); got != 0 {
		t.Fatalf("the reset link that ended past its window is still there")
	}
}

func TestSweepEndedWorksInBatchesAndStopsWhenItsContextEnds(t *testing.T) {
	e := newEnv(t, Options{})
	_, ws := e.setup()
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	past := now.Add(-EndedRetention - time.Hour)
	total := 2*endedBatch + 500
	tx, err := e.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := range total {
		if _, err := tx.Exec(`INSERT INTO invites (workspace_id, token_hash, email, role, created_at, expires_at)
			VALUES (?, ?, ?, 'member', ?, ?)`, ws, fmt.Sprintf("hash-%d", i), fmt.Sprintf("p%d@example.com", i), stamp(past.Add(-time.Hour)), stamp(past)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := SweepEnded(cancelled, e.db, now); err == nil {
		t.Fatal("a sweep with an ended context did not stop")
	}
	if got := countRows(t, e.db, `SELECT count(*) FROM invites`); got != total {
		t.Fatalf("invites after the stopped sweep = %d, want %d", got, total)
	}

	n, err := SweepEnded(context.Background(), e.db, now)
	if err != nil {
		t.Fatal(err)
	}
	if n != int64(total) {
		t.Fatalf("removed = %d, want %d", n, total)
	}
	if got := countRows(t, e.db, `SELECT count(*) FROM invites`); got != 0 {
		t.Fatalf("invites left = %d", got)
	}
}

func TestRetainEndedReturnsWhenItsContextEnds(t *testing.T) {
	e := newEnv(t, Options{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		RetainEnded(ctx, e.db, time.Hour)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("RetainEnded kept running after its context ended")
	}
}
