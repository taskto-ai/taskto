//go:build unix

package cliaccounts

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/unattended"
)

type unreadyKind struct{ unattended.Kind }

func (unreadyKind) Allowed(context.Context, *sql.Tx, unattended.Work) error {
	return errors.New("not ready yet")
}

func TestARunningTurnOutlivesAKindThatIsNotReady(t *testing.T) {
	a, c := newChildTurnEnv(t)
	clitest.WriteScenario(t, a.claudeConfig(), clitest.Scenario{SleepMS: 1500})
	ended := a.inBackground(c, "t1")
	eventually(t, "the turn didn't start", func() bool { return a.claudeRuns() == 1 })
	for range 3 {
		tx, err := a.db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		r, found, err := unattended.ByTurn(t.Context(), tx, c.name("t1"))
		if err != nil || !found {
			t.Fatalf("turn = %v, %v", found, err)
		}
		kinds := &Service{db: a.svc.db, policy: a.svc.policy, unattended: []unattended.Kind{unreadyKind{a.convs.ChildTurns()}}}
		err = kinds.rowAllowed(t.Context(), tx, r)
		_ = tx.Rollback()
		if _, refused := unattended.AsRefusal(err); err == nil || refused {
			t.Fatalf("allowed = %v", err)
		}
		if reason, err := kinds.whyWithdrawn(t.Context(), r.Turn); err == nil || reason != "" {
			t.Fatalf("withdrawn = %q, %v", reason, err)
		}
	}
	if events := <-ended; len(events) == 0 || done(events).Status != "ok" {
		t.Fatalf("turn = %+v", events)
	}
}
