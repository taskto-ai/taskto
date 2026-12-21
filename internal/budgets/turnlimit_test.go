package budgets

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/instancelimits"
)

type fakeGate struct {
	err error
}

func (g fakeGate) Reserve(context.Context, Turn) (*Reservation, error) { return nil, g.err }

func TestTurnLimitHoldsUnderParallelAdmissions(t *testing.T) {
	turns := instancelimits.NewCounter(instancelimits.Turns)
	turns.SetLimit(4)
	gate := LimitTurns(fakeGate{}, turns)
	var admitted, busy atomic.Int64
	var held sync.Map
	var wg sync.WaitGroup
	for i := range 100 {
		wg.Go(func() {
			r, err := gate.Reserve(context.Background(), Turn{User: int64(i)})
			if err != nil {
				if _, ok := instancelimits.AsFull(err); !ok {
					t.Errorf("turn %d: %v", i, err)
				}
				busy.Add(1)
				return
			}
			admitted.Add(1)
			held.Store(i, r)
		})
	}
	wg.Wait()
	if admitted.Load() != 4 || busy.Load() != 96 {
		t.Fatalf("admitted %d and refused %d, want 4 and 96", admitted.Load(), busy.Load())
	}
}

func TestLoweringTheTurnLimitNeverCutsARunningTurn(t *testing.T) {
	turns := instancelimits.NewCounter(instancelimits.Turns)
	turns.SetLimit(5)
	gate := LimitTurns(fakeGate{}, turns)
	var running []*Reservation
	for range 5 {
		r, err := gate.Reserve(context.Background(), Turn{})
		if err != nil {
			t.Fatal(err)
		}
		running = append(running, r)
	}
	turns.SetLimit(1)
	if turns.Held() != 5 {
		t.Fatalf("held = %d, the lowered limit changed what runs", turns.Held())
	}
	if _, err := gate.Reserve(context.Background(), Turn{}); err == nil {
		t.Fatal("a new turn was admitted over the lowered limit")
	}
	for _, r := range running[:4] {
		r.Release(context.Background())
	}
	if _, err := gate.Reserve(context.Background(), Turn{}); err == nil {
		t.Fatal("a turn was admitted while one still runs at the limit of 1")
	}
	running[4].EndTurn()
	if _, err := gate.Reserve(context.Background(), Turn{}); err != nil {
		t.Fatalf("no turn runs and the limit is 1: %v", err)
	}
}

func TestAContinuationOfARunningTurnIsNeverRefused(t *testing.T) {
	turns := instancelimits.NewCounter(instancelimits.Turns)
	turns.SetLimit(1)
	gate := LimitTurns(fakeGate{}, turns)
	first, err := gate.Reserve(context.Background(), Turn{})
	if err != nil {
		t.Fatal(err)
	}
	next, err := gate.Reserve(context.Background(), Turn{Continuation: true})
	if err != nil {
		t.Fatalf("the continuation of a running turn was refused: %v", err)
	}
	first.Release(context.Background())
	if _, err := gate.Reserve(context.Background(), Turn{}); err == nil {
		t.Fatal("the continuation holds the slot, a new turn must wait")
	}
	next.Release(context.Background())
	if turns.Held() != 0 {
		t.Fatalf("held = %d", turns.Held())
	}
}

func TestARefusedBudgetFreesTheTurnSlot(t *testing.T) {
	turns := instancelimits.NewCounter(instancelimits.Turns)
	turns.SetLimit(1)
	boom := errors.New("budget")
	if _, err := LimitTurns(fakeGate{err: boom}, turns).Reserve(context.Background(), Turn{}); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if turns.Held() != 0 {
		t.Fatalf("held = %d after a refused reservation", turns.Held())
	}
}

func TestAnUnknownOutcomeFreesTheTurnSlot(t *testing.T) {
	turns := instancelimits.NewCounter(instancelimits.Turns)
	turns.SetLimit(1)
	r, err := LimitTurns(fakeGate{}, turns).Reserve(context.Background(), Turn{})
	if err != nil {
		t.Fatal(err)
	}
	r.Unknown(context.Background())
	if turns.Held() != 0 {
		t.Fatalf("held = %d", turns.Held())
	}
}
