package nodes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"
)

func countOf(t *testing.T, d *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := d.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func clockAt(s *Service, at time.Time) {
	s.now = func() time.Time { return at }
}

func withChildren(t *testing.T, d *sql.DB, node int64, conversation int64) {
	t.Helper()
	mustExec(t, d, `INSERT INTO cli_accounts (user_id, cli, slot, state, node_id) VALUES (1, 'claude', ?, 'connected', ?)`, node, node)
	mustExec(t, d, `INSERT INTO node_turns (execution, turn_id, node_id, user_id, workspace_id, conversation_id, account_id, generation, cli, slot, started_at, deadline_at, tools_nonce)
		SELECT ?, ?, node_id, user_id, 1, ?, id, generation, cli, slot, 1000, 1000 + 1800000, 'nnnnnnnnnnnnnnnnnnnn' FROM cli_accounts WHERE node_id = ?`,
		fmt.Sprintf("turn-%d", node), fmt.Sprintf("turn-%d", node), conversation, node)
	mustExec(t, d, `INSERT INTO node_waits(user_id,node_id,workspace_id,conversation_id,account_id,generation,entry,content,created_at,expires_at) VALUES(1,?,1,?,1,0,?,'hello',1000,2000)`, node, conversation, node)
	mustExec(t, d, `INSERT INTO node_jobs(token, user_id, node_id, workspace_id, conversation_id, account_id, generation, command, created_at, deadline_at)
		VALUES (?, 1, ?, 1, ?, 1, 1, 'x', 1, 2)`, fmt.Sprintf("j%032x", node), node, conversation)
	mustExec(t, d, `INSERT INTO node_addresses(node_id, address, last_used) VALUES (?, '203.0.113.1', 1)`, node)
	mustExec(t, d, `INSERT INTO cli_expiry (conversation_id, user_id, identity, workspace_id, node_id) SELECT ?, 1, cli_identity, 1, ? FROM users WHERE id = 1`, conversation, node)
	mustExec(t, d, `INSERT INTO cli_file_copies (conversation_id, space_id, generation, folder, base_commit, node_id) VALUES (?, ?, 1, ?, 'c', ?)`, conversation, node, fmt.Sprintf("f%d", node), node)
}

var childTables = []string{"node_turns", "node_waits", "node_jobs", "node_addresses", "node_workspaces", "cli_accounts", "cli_expiry", "cli_file_copies"}

func childRows(t *testing.T, d *sql.DB, node int64) int {
	t.Helper()
	var total int
	for _, table := range childTables {
		total += countOf(t, d, `SELECT count(*) FROM `+table+` WHERE node_id = ?`, node)
	}
	return total
}

func nodeRow(t *testing.T, d *sql.DB, node int64) bool {
	t.Helper()
	return countOf(t, d, `SELECT count(*) FROM nodes WHERE id = ?`, node) == 1
}

func TestSweepRemovedDeletesOnlyComputersRemovedPastTheWindow(t *testing.T) {
	ctx := context.Background()
	s, d := setup(t)
	mustExec(t, d, `INSERT INTO conversations (id, workspace_id, owner_id, agent_id) VALUES (10, 1, 1, 90)`)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	old := confirmed(t, s, 1, 1)
	recent := confirmed(t, s, 1, 1)
	live := confirmed(t, s, 1, 1)
	for _, n := range []Pending{old, recent, live} {
		withChildren(t, d, n.ID, 10)
	}
	rejected, err := s.Redeem(ctx, mustCode(t, s, 1), Metadata{Name: "rejected"})
	if err != nil {
		t.Fatal(err)
	}

	clockAt(s, start)
	if err := s.Revoke(ctx, 1, old.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Revoke(ctx, 1, rejected.ID); err != nil {
		t.Fatal(err)
	}
	clockAt(s, start.Add(RemovedRetention-time.Hour))
	if err := s.Revoke(ctx, 1, recent.ID); err != nil {
		t.Fatal(err)
	}

	clockAt(s, start.Add(RemovedRetention+time.Minute))
	n, err := s.SweepRemoved(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("removed %d computers, want 2", n)
	}
	for _, gone := range []int64{old.ID, rejected.ID} {
		if nodeRow(t, d, gone) || childRows(t, d, gone) != 0 {
			t.Fatalf("computer %d or its rows are still there", gone)
		}
	}
	if !nodeRow(t, d, recent.ID) || childRows(t, d, recent.ID) == 0 {
		t.Fatal("a computer removed inside the window was swept")
	}
	if !nodeRow(t, d, live.ID) || childRows(t, d, live.ID) == 0 {
		t.Fatal("a live computer was swept")
	}
	if _, _, err := s.Authenticate(ctx, live.Credential); err != nil {
		t.Fatalf("the live computer no longer authenticates: %v", err)
	}
	if again, err := s.SweepRemoved(ctx); err != nil || again != 0 {
		t.Fatalf("a second sweep removed %d, %v", again, err)
	}
	clockAt(s, start.Add(2*RemovedRetention))
	if later, err := s.SweepRemoved(ctx); err != nil || later != 1 {
		t.Fatalf("the sweep after the recent one's window removed %d, %v", later, err)
	}
	if nodeRow(t, d, recent.ID) || childRows(t, d, recent.ID) != 0 {
		t.Fatal("the recently removed computer is still there after its window")
	}
}

func TestTheCredentialOfASweptComputerIsRefusedAndItsIDIsNeverGivenAgain(t *testing.T) {
	ctx := context.Background()
	s, d := setup(t)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clockAt(s, start)
	old := confirmed(t, s, 1, 1)
	if err := s.Revoke(ctx, 1, old.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.refusal(ctx, old.Credential); !errors.Is(err, errNodeRevoked) {
		t.Fatalf("before the sweep: %v", err)
	}

	clockAt(s, start.Add(RemovedRetention+time.Hour))
	if n, err := s.SweepRemoved(ctx); err != nil || n != 1 {
		t.Fatalf("sweep: %d %v", n, err)
	}
	if _, _, err := s.Authenticate(ctx, old.Credential); !errors.Is(err, ErrRefused) {
		t.Fatalf("authenticate: %v", err)
	}
	if _, err := s.connectable(ctx, old.Credential); !errors.Is(err, ErrRefused) {
		t.Fatalf("connectable: %v", err)
	}
	if err := s.refusal(ctx, old.Credential); !errors.Is(err, ErrRefused) || errors.Is(err, errNodeRevoked) {
		t.Fatalf("refusal: %v", err)
	}
	if live, err := s.liveAt(ctx, old.ID, 1, lossEpochs{}); err != nil || live {
		t.Fatalf("liveAt: %v %v", live, err)
	}
	if got := s.nodeEpochs([]int64{old.ID}); len(got) != 0 {
		t.Fatalf("epochs of a swept computer: %v", got)
	}

	fresh := confirmed(t, s, 1, 1)
	if fresh.ID <= old.ID {
		t.Fatalf("id %d was given again after %d", fresh.ID, old.ID)
	}
	if id, _, err := s.Authenticate(ctx, old.Credential); err == nil || id == fresh.ID {
		t.Fatalf("the old credential reached the new computer: %d %v", id, err)
	}
	if countOf(t, d, `SELECT seq FROM sqlite_sequence WHERE name = 'nodes'`) < int(fresh.ID) {
		t.Fatal("the id counter is not kept")
	}
}

func TestSweepRemovedKeepsAComputerThatStillHasSomethingLiveOrNamedByAChoice(t *testing.T) {
	ctx := context.Background()
	s, d := setup(t)
	mustExec(t, d, `INSERT INTO conversations (id, workspace_id, owner_id, agent_id) VALUES (10, 1, 1, 90)`)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clockAt(s, start)

	cases := []struct {
		name   string
		query  string
		before bool
	}{
		{"a running job", `INSERT INTO node_jobs(token, user_id, node_id, workspace_id, conversation_id, account_id, generation, command, created_at, deadline_at) VALUES ('j' || printf('%032x', :node), 1, :node, 1, 10, 1, 1, 'x', 1, 2)`, false},
		{"a job waiting to be sent", `INSERT INTO node_jobs(token, user_id, node_id, workspace_id, conversation_id, account_id, generation, command, state, ended_at, wait, created_at, deadline_at) VALUES ('j' || printf('%032x', :node), 1, :node, 1, 10, 1, 1, 'x', 'exited', 1, 'open', 1, 2)`, false},
		{"a waiting message", `INSERT INTO node_waits(user_id,node_id,workspace_id,conversation_id,account_id,generation,entry,content,created_at,expires_at) VALUES(1,:node,1,10,1,0,1,'hello',1000,2000)`, false},
		{"a browser choice", `INSERT INTO browser_locations(user_id,node_id,set_at) VALUES(1,:node,1)`, true},
		{"a browser route", `INSERT INTO browser_routes(user_id,node_id,set_at) VALUES(1,:node,1)`, true},
	}
	kept := map[string]int64{}
	for _, c := range cases {
		n := confirmed(t, s, 1, 1)
		if c.before {
			mustExec(t, d, c.query, sql.Named("node", n.ID))
		}
		if err := s.Revoke(ctx, 1, n.ID); err != nil {
			t.Fatal(err)
		}
		kept[c.name] = n.ID
		if !c.before {
			mustExec(t, d, c.query, sql.Named("node", n.ID))
		}
	}
	gone := confirmed(t, s, 1, 1)
	if err := s.Revoke(ctx, 1, gone.ID); err != nil {
		t.Fatal(err)
	}

	clockAt(s, start.Add(RemovedRetention+time.Hour))
	if n, err := s.SweepRemoved(ctx); err != nil || n != 1 {
		t.Fatalf("sweep: %d %v", n, err)
	}
	if nodeRow(t, d, gone.ID) {
		t.Fatal("the computer with nothing holding it was kept")
	}
	for name, id := range kept {
		if !nodeRow(t, d, id) {
			t.Fatalf("a computer with %s was swept", name)
		}
	}
	loc, err := s.BrowserLocation(ctx, 1)
	if err != nil || !loc.Gone {
		t.Fatalf("the browser choice no longer says its computer is gone: %+v %v", loc, err)
	}

	mustExec(t, d, `DELETE FROM browser_locations`)
	mustExec(t, d, `DELETE FROM browser_routes`)
	mustExec(t, d, `UPDATE node_waits SET state='canceled', content='', ended_at=1`)
	mustExec(t, d, `UPDATE node_jobs SET state='lost', ended_at=1, wait='canceled'`)
	if n, err := s.SweepRemoved(ctx); err != nil || n != int64(len(cases)) {
		t.Fatalf("sweep after the holds ended: %d %v", n, err)
	}
}

func TestSweepRemovedWorksInBatchesAndStopsWhenItsContextEnds(t *testing.T) {
	s, d := setup(t)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	total := removedBatch*2 + 7
	for i := range total {
		mustExec(t, d, `INSERT INTO nodes(user_id, identity, credential_hash, name, os, version, address, phrase, expires_at, confirmed_at, removed_at) SELECT 1, cli_identity, ?, 'n', 'linux', '1', '', '', 1, 1, ? FROM users WHERE id = 1`,
			[]byte(fmt.Sprintf("hash-%d", i)), start.UnixMilli())
	}
	clockAt(s, start.Add(RemovedRetention+time.Hour))

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if n, err := s.SweepRemoved(cancelled); err == nil || n != 0 {
		t.Fatalf("a sweep with an ended context removed %d, %v", n, err)
	}
	if got := countOf(t, d, `SELECT count(*) FROM nodes`); got != total {
		t.Fatalf("%d computers left after a refused sweep, want %d", got, total)
	}

	n, err := s.SweepRemoved(context.Background())
	if err != nil || n != int64(total) {
		t.Fatalf("sweep: %d %v", n, err)
	}
	if got := countOf(t, d, `SELECT count(*) FROM nodes`); got != 0 {
		t.Fatalf("%d computers left", got)
	}
}

func TestRetainRemovedSweepsAtStartAndStopsWhenItsContextEnds(t *testing.T) {
	s, d := setup(t)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mustExec(t, d, `INSERT INTO nodes(user_id, identity, credential_hash, name, os, version, address, phrase, expires_at, confirmed_at, removed_at) SELECT 1, cli_identity, x'01', 'n', 'linux', '1', '', '', 1, 1, ? FROM users WHERE id = 1`, start.UnixMilli())
	clockAt(s, start.Add(RemovedRetention+time.Hour))

	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.RetainRemoved(ctx, time.Hour)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for countOf(t, d, `SELECT count(*) FROM nodes`) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("the first sweep did not run at start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("RetainRemoved did not stop when its context ended")
	}
}
