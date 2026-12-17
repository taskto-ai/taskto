//go:build unix

package cliaccounts

import (
	"context"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker/clitest"
)

func TestAComputersGraceLengthensTheWaitBudgetAndNeverShortensIt(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	ctx := context.Background()
	for _, tc := range []struct {
		name    string
		seconds any
		want    time.Duration
	}{
		{"a computer that says nothing", nil, 11 * time.Minute},
		{"a grace below today's budget", 60, 11 * time.Minute},
		{"today's grace", 600, 11 * time.Minute},
		{"the longest grace", 1800, 31 * time.Minute},
		{"a grace of 20 minutes", 1200, 21 * time.Minute},
	} {
		if _, err := e.db.Exec(`UPDATE nodes SET grace_seconds=? WHERE id=?`, tc.seconds, n.id); err != nil {
			t.Fatal(err)
		}
		if got := e.svc.nodeBudget(ctx, n.id); got != tc.want {
			t.Errorf("%s: the budget is %v, want %v", tc.name, got, tc.want)
		}
	}
	if got := e.svc.nodeBudget(ctx, n.id+1000); got != nodeWaitBudget {
		t.Errorf("an unknown computer: %v", got)
	}
}

func TestTheWaitForAComputerNeverPassesTheTurnsDeadline(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	ctx := context.Background()
	if _, err := e.db.Exec(`UPDATE nodes SET grace_seconds=1800 WHERE id=?`, n.id); err != nil {
		t.Fatal(err)
	}
	turn := &nodeTurn{s: e.svc}
	now := e.svc.clock()
	soon := nodeRow{node: n.id, deadlineAt: now.Add(5 * time.Minute).UnixMilli()}
	if got := turn.cutoff(ctx, soon, now); !got.Equal(time.UnixMilli(soon.deadlineAt)) {
		t.Fatalf("the wait ends at %v, past the deadline %v", got, time.UnixMilli(soon.deadlineAt))
	}
	late := nodeRow{node: n.id, deadlineAt: now.Add(2 * time.Hour).UnixMilli()}
	if got := turn.cutoff(ctx, late, now); !got.Equal(now.Add(31 * time.Minute)) {
		t.Fatalf("the wait ends at %v, want the budget of 31 minutes", got)
	}
	if turn.waitOver(ctx, late, now.Add(-20*time.Minute)) {
		t.Fatal("a computer that says 30 minutes was given up after 20")
	}
	if !turn.waitOver(ctx, late, now.Add(-32*time.Minute)) {
		t.Fatal("a wait past its budget was not given up")
	}
	if _, err := e.db.Exec(`UPDATE nodes SET grace_seconds=NULL WHERE id=?`, n.id); err != nil {
		t.Fatal(err)
	}
	if !turn.waitOver(ctx, late, now.Add(-12*time.Minute)) {
		t.Fatal("a computer that says nothing kept its wait past today's 11 minutes")
	}
}
