package main

import (
	"context"
	"errors"
	"time"

	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/routines"
)

type checkHost interface {
	Mode() string
	FilesWorker() clifiles.Worker
	Account(ctx context.Context, user int64) (cliowner.Account, error)
}

type routineChecker struct{ host checkHost }

type routineWaits struct{ host *cliaccounts.Service }

func (w routineWaits) RoutineWait(ctx context.Context, user int64, turn string) (routines.Wait, error) {
	wait, err := w.host.RoutineWait(ctx, user, turn)
	out := routines.Wait{Since: wait.Since, Until: wait.Until, Waited: time.Duration(wait.WaitedMS) * time.Millisecond, Expired: wait.Expired}
	for _, q := range wait.Asked {
		out.Asked = append(out.Asked, routines.Question{Tool: q.Tool, Kind: string(q.Kind), Input: q.Input, InputCut: q.InputCut})
	}
	return out, err
}

type prechecker interface {
	Precheck(ctx context.Context, a cliowner.Account, command string) (cliworker.PrecheckResult, error)
}

func (c routineChecker) Check(ctx context.Context, _, user int64, command string) (routines.CheckResult, error) {
	if c.host.Mode() != string(cliaccounts.Container) {
		return routines.CheckResult{}, routines.ErrCheckUnavailable
	}
	worker, ok := c.host.FilesWorker().(prechecker)
	if !ok {
		return routines.CheckResult{}, routines.ErrCheckUnavailable
	}
	account, err := c.host.Account(ctx, user)
	if err != nil {
		return routines.CheckResult{}, err
	}
	res, err := worker.Precheck(ctx, account, command)
	if errors.Is(err, cliworker.ErrPrecheckUnsupported) {
		return routines.CheckResult{}, routines.ErrCheckUnavailable
	}
	if err != nil {
		return routines.CheckResult{}, err
	}
	return routines.CheckResult{Exit: res.Exit, Output: res.Output, TimedOut: res.TimedOut, Truncated: res.Truncated}, nil
}
