//go:build unix

package cliaccounts

import (
	"context"
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
	"taskto.ai/taskto/internal/cliworker"
)

func TestSwitchingListsAreNeverNil(t *testing.T) {
	e := newEnv(t, LocalUnsafe, nil)
	owner, _ := e.setup()
	got, err := e.svc.state(context.Background(), owner.id)
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, got)
}

func TestAccountLimitsAreNeverNil(t *testing.T) {
	e := newEnv(t, LocalUnsafe, nil)
	owner, _ := e.setup()
	e.addAccount(owner.id, cliworker.Claude, 1, "connected")
	if _, err := e.db.Exec(`UPDATE cli_accounts SET limits = 'null' WHERE user_id = ?`, owner.id); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.account(context.Background(), owner.id, ref{cli: cliworker.Claude})
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, got)
}

func TestComputerAgentsAreNeverNil(t *testing.T) {
	e := newTurnEnv(t)
	got, err := e.svc.computerAgents(context.Background(), e.owner.id, e.ws, false)
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, got)
	e.addNode(e.owner.id, 0, "Laptop")
	e.link()
	if got, err = e.svc.computerAgents(context.Background(), e.owner.id, e.ws, false); err != nil || len(got.Computers) != 1 {
		t.Fatal(got, err)
	}
	nonnull.Require(t, got)
}
