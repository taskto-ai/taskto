package main

import (
	"context"
	"errors"

	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/routines"
)

type routineChecker struct{ accounts *cliaccounts.Service }

type prechecker interface {
	Precheck(ctx context.Context, a cliowner.Account, command string) (cliworker.PrecheckResult, error)
}

func (c routineChecker) Check(ctx context.Context, _, user int64, command string) (routines.CheckResult, error) {
	worker, ok := c.accounts.FilesWorker().(prechecker)
	if !ok {
		return routines.CheckResult{}, routines.ErrCheckUnavailable
	}
	account, err := c.accounts.Account(ctx, user)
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
