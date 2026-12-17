package main

import (
	"context"
	"errors"
	"testing"

	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/routines"
)

type fakeCheckWorker struct {
	clifiles.Worker
	calls int
	err   error
}

func (f *fakeCheckWorker) Precheck(context.Context, cliowner.Account, string) (cliworker.PrecheckResult, error) {
	f.calls++
	return cliworker.PrecheckResult{Exit: 0, Output: "news"}, f.err
}

type fakeCheckHost struct {
	mode   string
	worker clifiles.Worker
}

func (f fakeCheckHost) Mode() string                 { return f.mode }
func (f fakeCheckHost) FilesWorker() clifiles.Worker { return f.worker }
func (f fakeCheckHost) Account(context.Context, int64) (cliowner.Account, error) {
	return cliowner.Account{}, nil
}

func TestRoutineCheckNeverRunsOutsideTheIsolatedWorker(t *testing.T) {
	for _, mode := range []string{"off", string(cliaccounts.Local), string(cliaccounts.LocalUnsafe), ""} {
		worker := &fakeCheckWorker{}
		_, err := routineChecker{host: fakeCheckHost{mode: mode, worker: worker}}.Check(context.Background(), 1, 1, "echo hi")
		if !errors.Is(err, routines.ErrCheckUnavailable) || worker.calls != 0 {
			t.Fatalf("mode %q: err = %v, calls = %d", mode, err, worker.calls)
		}
	}
}

func TestRoutineCheckRunsOnTheContainerWorker(t *testing.T) {
	worker := &fakeCheckWorker{}
	res, err := routineChecker{host: fakeCheckHost{mode: string(cliaccounts.Container), worker: worker}}.Check(context.Background(), 1, 1, "echo hi")
	if err != nil || res.Output != "news" || worker.calls != 1 {
		t.Fatalf("res = %+v, err = %v, calls = %d", res, err, worker.calls)
	}
}

func TestRoutineCheckMapsAWorkerThatCannotCheck(t *testing.T) {
	worker := &fakeCheckWorker{err: cliworker.ErrPrecheckUnsupported}
	_, err := routineChecker{host: fakeCheckHost{mode: string(cliaccounts.Container), worker: worker}}.Check(context.Background(), 1, 1, "echo hi")
	if !errors.Is(err, routines.ErrCheckUnavailable) {
		t.Fatalf("err = %v", err)
	}
}
