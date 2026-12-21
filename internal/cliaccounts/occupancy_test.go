package cliaccounts

import (
	"context"
	"errors"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
)

type outOfProcessWorker struct{ Worker }

type inProcessWorker struct {
	Worker
	occupancy cliworker.Occupancy
}

func (w inProcessWorker) Occupancy() cliworker.Occupancy { return w.occupancy }

type remoteOccupant struct {
	Worker
	occupancy cliworker.Occupancy
	err       error
}

func (w remoteOccupant) Occupancy(context.Context) (cliworker.Occupancy, error) {
	return w.occupancy, w.err
}

func TestTurnOccupancyIsReadFromAWorkerInThisProcessOrAnother(t *testing.T) {
	ctx := context.Background()
	var none *Service
	if _, ok, _ := none.TurnOccupancy(ctx); ok {
		t.Fatal("a missing service reported an occupancy")
	}
	if _, ok, _ := New(nil, Off, inProcessWorker{}).TurnOccupancy(ctx); ok {
		t.Fatal("CLI workers that are off reported an occupancy")
	}
	if _, ok, _ := New(nil, Container, outOfProcessWorker{}).TurnOccupancy(ctx); ok {
		t.Fatal("a worker that keeps no figure reported an occupancy")
	}
	want := cliworker.Occupancy{Running: 2, Waiting: 1, MaxTurns: 8, MaxPerUser: 3, BusiestPerson: 2}
	got, ok, err := New(nil, Local, inProcessWorker{occupancy: want}).TurnOccupancy(ctx)
	if err != nil || !ok || got != want {
		t.Fatalf("local: %+v %v %v", got, ok, err)
	}
	got, ok, err = New(nil, Container, remoteOccupant{occupancy: want}).TurnOccupancy(ctx)
	if err != nil || !ok || got != want {
		t.Fatalf("remote: %+v %v %v", got, ok, err)
	}
	gone := errors.New("the worker is gone")
	if _, ok, err := New(nil, Container, remoteOccupant{err: gone}).TurnOccupancy(ctx); !ok || !errors.Is(err, gone) {
		t.Fatalf("a worker that fails: %v %v", ok, err)
	}
}

func TestTurnOccupancyOfTheRemoteWorkerClientIsUnreachableNotZero(t *testing.T) {
	s := New(nil, Container, RemoteWorker(cliworker.NewRemote(t.TempDir()+"/none.sock")))
	o, ok, err := s.TurnOccupancy(context.Background())
	if !ok || err == nil || o != (cliworker.Occupancy{}) {
		t.Fatalf("%+v %v %v", o, ok, err)
	}
}
