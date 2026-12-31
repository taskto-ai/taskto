//go:build unix

package cliaccounts

import (
	"context"
	"testing"
	"time"

	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/instancelimits"
	"taskto.ai/taskto/internal/unattended"
	"taskto.ai/taskto/internal/usageprices"
)

func (x *errandEnv) gate(limit int) *instancelimits.Counter {
	slots := instancelimits.NewCounter(instancelimits.Turns)
	slots.SetLimit(limit)
	x.svc.SetBudgets(budgets.LimitTurnsAfter(x.svc.Counted(), budgets.New(x.db, usageprices.New(x.db)), slots))
	return slots
}

func (x *errandEnv) newTurn() chan error {
	asked := make(chan error, 1)
	gate := x.svc.budget
	go func() {
		_, err := gate.Reserve(context.Background(), budgets.Turn{Workspace: x.ws, User: x.owner.id, ID: "new"})
		asked <- err
	}()
	return asked
}

func (x *errandEnv) stillWaits(asked chan error, when string) {
	x.t.Helper()
	select {
	case err := <-asked:
		x.t.Fatalf("a new turn was answered %s: %v", when, err)
	case <-time.After(200 * time.Millisecond):
	}
}

func (x *errandEnv) answered(asked chan error, full bool) {
	x.t.Helper()
	select {
	case err := <-asked:
		if _, refused := instancelimits.AsFull(err); refused != full || !full && err != nil {
			x.t.Fatalf("the new turn = %v, want refused %v", err, full)
		}
	case <-time.After(8 * time.Second):
		x.t.Fatal("the new turn still waits")
	}
}

func (x *errandEnv) orphan() {
	x.t.Helper()
	cut, ended := x.runningOrdinary()
	cut()
	x.ends(ended)
	x.restartServer()
}

func TestNoTurnTakesASlotBeforeTheRunningOnesAreCounted(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.runningErrand()
	x.restartServer()
	x.gate(1)
	asked := x.newTurn()
	x.stillWaits(asked, "before the count")
	x.svc.StartUnattended()
	x.answered(asked, true)
}

func TestAPersonalTurnOnlyTheWorkerKnowsIsCountedFirst(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.orphan()
	slots := x.gate(1)
	release := make(chan struct{})
	put(x.relay, &x.relay.eachKnown, func(ctx context.Context) {
		select {
		case <-release:
		case <-ctx.Done():
		}
	})
	asked := x.newTurn()
	x.svc.StartUnattended()
	x.stillWaits(asked, "before the worker said what it runs")
	close(release)
	x.answered(asked, true)
	x.staysAtOne(slots, "for the one turn that runs")
}

func TestARowThatARequestHoldsIsCountedFirstAndSettledLater(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.runningErrand()
	x.restartServer()
	unlock, err := x.svc.lockTurn(t.Context(), x.id("t1"))
	if err != nil {
		t.Fatal(err)
	}
	slots := x.gate(1)
	asked := x.newTurn()
	x.svc.StartUnattended()
	x.answered(asked, true)
	x.staysAtOne(slots, "while a request holds it")
	unlock()
	eventually(t, "the turn was never held", func() bool { return x.svc.holdsTurn(x.id("t1")) })
	x.staysAtOne(slots, "after it was settled")
}

func TestAProvisionalSlotOfATurnThatIsOverIsGivenBack(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.claimed("t1")
	x.sql(`UPDATE unattended_turns SET launches = 1`)
	unlock, err := x.svc.lockTurn(t.Context(), x.id("t1"))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	slots := x.slots(0)
	if err := x.svc.RebuildHolds(t.Context()); err == nil || slots.Held() != 1 {
		t.Fatalf("rebuilt: %v, %d slots", err, slots.Held())
	}
	x.sql(`UPDATE unattended_turns SET state = 'ended', ended_at = 1`)
	x.relay.unreachable(true)
	if err := x.svc.RebuildHolds(t.Context()); err == nil || slots.Held() != 1 {
		t.Fatalf("with a worker that says nothing: %v, %d slots", err, slots.Held())
	}
	x.relay.unreachable(false)
	if err := x.svc.RebuildHolds(t.Context()); err != nil || slots.Held() != 0 {
		t.Fatalf("after its end: %v, %d slots", err, slots.Held())
	}
}

func TestATurnThatIsCountedIsNotRefusedByItsOwnSlot(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.claimed("t1")
	x.sql(`UPDATE unattended_turns SET launches = 1`)
	unlock, err := x.svc.lockTurn(t.Context(), x.id("t1"))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	slots := x.slots(1)
	_ = x.svc.RebuildHolds(t.Context())
	p, c := conversations.Principal{User: x.owner.id, Workspace: x.ws, Conversation: x.conv}, choice{}
	reserved, err := x.svc.reserveTurn(t.Context(), p, x.id("t1"), c, "claude", "default")
	if err != nil {
		t.Fatalf("its own request = %v", err)
	}
	x.svc.holdTurn(t.Context(), x.id("t1"), p, reserved)
	if n := slots.Held(); n != 1 {
		t.Fatalf("%d slots held", n)
	}
	if _, err := x.svc.reserveTurn(t.Context(), p, x.id("t2"), c, "claude", "default"); err == nil {
		t.Fatal("another turn passed the limit")
	}
}

func TestTheGateOpensWithoutADatabaseThatAnswers(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.svc.countWithin = 500 * time.Millisecond
	x.sql(`ALTER TABLE node_turns RENAME TO node_turns_away`)
	x.gate(1)
	asked := x.newTurn()
	x.svc.StartUnattended()
	x.stillWaits(asked, "before the count could be done")
	x.answered(asked, false)
}

func TestTheGateOpensAfterOneTryOfAWorkerThatDoesntAnswer(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.svc.countWithin, x.svc.inventoryWait = time.Hour, 500*time.Millisecond
	put(x.relay, &x.relay.eachKnown, func(ctx context.Context) { <-ctx.Done() })
	x.gate(1)
	asked := x.newTurn()
	x.svc.StartUnattended()
	x.stillWaits(asked, "before the worker had its time")
	x.answered(asked, false)
}

func TestAnOwedStopDoesntWaitForAWorkersList(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.svc.inventoryWait = 200 * time.Millisecond
	ended := x.runningErrand()
	put(x.relay, &x.relay.eachKnown, func(ctx context.Context) { <-ctx.Done() })
	if err := x.withdraw(); err != nil {
		t.Fatal(err)
	}
	x.svc.StartUnattended()
	x.ends(ended)
	eventually(t, "the stop is still owed", func() bool { s, _ := x.state("t1"); return s == string(unattended.Ended) })
}
