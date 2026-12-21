package cliaccounts

import (
	"testing"

	"taskto.ai/taskto/internal/cliworker"
)

type outOfProcessWorker struct{ Worker }

type inProcessWorker struct {
	Worker
	occupancy cliworker.Occupancy
}

func (w inProcessWorker) Occupancy() cliworker.Occupancy { return w.occupancy }

func TestTurnOccupancyIsKnownOnlyForAWorkerInThisProcess(t *testing.T) {
	var none *Service
	if _, ok := none.TurnOccupancy(); ok {
		t.Fatal("a missing service reported an occupancy")
	}
	if _, ok := New(nil, Off, inProcessWorker{}).TurnOccupancy(); ok {
		t.Fatal("CLI workers that are off reported an occupancy")
	}
	if _, ok := New(nil, Container, outOfProcessWorker{}).TurnOccupancy(); ok {
		t.Fatal("a worker in another process reported an occupancy")
	}
	want := cliworker.Occupancy{Running: 2, Waiting: 1, MaxTurns: 8, MaxPerUser: 3, BusiestPerson: 2}
	got, ok := New(nil, Local, inProcessWorker{occupancy: want}).TurnOccupancy()
	if !ok || got != want {
		t.Fatalf("%+v %v", got, ok)
	}
}
