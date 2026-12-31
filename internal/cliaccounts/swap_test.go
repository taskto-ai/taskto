//go:build unix

package cliaccounts

import (
	"context"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
)

type swapWorker struct{ cur atomic.Pointer[Worker] }

func (e *env) canSwap() bool { return e.swap == nil && !e.loginStarted.Load() }

func (e *env) swappable() *swapWorker {
	e.t.Helper()
	if e.swap != nil {
		return e.swap
	}
	if !e.canSwap() {
		e.t.Fatal("swappable replaces the service's worker, which a login's watcher reads without a lock: call it before the first login")
	}
	e.swap = &swapWorker{}
	e.swap.use(LocalWorker(e.worker))
	e.svc.worker = accountWorker{w: e.swap, s: e.svc}
	return e.swap
}

func (s *swapWorker) use(w Worker) { s.cur.Store(&w) }
func (s *swapWorker) w() Worker    { return *s.cur.Load() }

func (s *swapWorker) Available(cli cliworker.CLI) bool { return s.w().Available(cli) }

func (s *swapWorker) AvailabilityMap(ctx context.Context) (map[cliworker.CLI]bool, error) {
	if av, ok := s.w().(interface {
		AvailabilityMap(context.Context) (map[cliworker.CLI]bool, error)
	}); ok {
		return av.AvailabilityMap(ctx)
	}
	out := map[cliworker.CLI]bool{}
	for _, cli := range cliworker.Binaries {
		out[cli] = s.w().Available(cli)
	}
	return out, nil
}

func (s *swapWorker) StartLogin(a cliowner.Account, cli cliworker.CLI, slot cliworker.Slot) (cliworker.LoginInfo, error) {
	return s.w().StartLogin(a, cli, slot)
}

func (s *swapWorker) LoginInfo(a cliowner.Account, cli cliworker.CLI, slot cliworker.Slot) (cliworker.LoginInfo, error) {
	return s.w().LoginInfo(a, cli, slot)
}

func (s *swapWorker) SubmitLoginCode(a cliowner.Account, cli cliworker.CLI, slot cliworker.Slot, code string) error {
	return s.w().SubmitLoginCode(a, cli, slot, code)
}

func (s *swapWorker) CancelLogin(a cliowner.Account, cli cliworker.CLI, slot cliworker.Slot) error {
	return s.w().CancelLogin(a, cli, slot)
}

func (s *swapWorker) Status(ctx context.Context, a cliowner.Account, cli cliworker.CLI, slot cliworker.Slot) (cliworker.AuthStatus, error) {
	return s.w().Status(ctx, a, cli, slot)
}

func (s *swapWorker) Logout(ctx context.Context, a cliowner.Account, cli cliworker.CLI, slot cliworker.Slot) error {
	return s.w().Logout(ctx, a, cli, slot)
}

func (s *swapWorker) Forget(ctx context.Context, a cliowner.Account) error {
	return s.w().Forget(ctx, a)
}

func (s *swapWorker) Reconcile(ctx context.Context, census cliworker.Census) error {
	return s.w().Reconcile(ctx, census)
}

func (s *swapWorker) Authority(ctx context.Context) (cliworker.Authority, error) {
	return s.w().Authority(ctx)
}

func (s *swapWorker) StartTurn(spec cliworker.TurnSpec) (Turn, bool, error) {
	return s.w().StartTurn(spec)
}

func (s *swapWorker) FindTurn(a cliowner.Account, id string) (Turn, error) {
	return s.w().FindTurn(a, id)
}

func (s *swapWorker) StopTurn(a cliowner.Account, id string) error { return s.w().StopTurn(a, id) }

func (s *swapWorker) Mark(ctx context.Context) (cliworker.Mark, error) { return s.w().Mark(ctx) }

func (s *swapWorker) BeginTurn(ctx context.Context, a cliowner.Account, id string, launch int, m cliworker.Mark) error {
	return s.w().BeginTurn(ctx, a, id, launch, m)
}

func (s *swapWorker) AllowQuestion(ctx context.Context, a cliowner.Account, id, question string, m cliworker.Mark) error {
	return s.w().AllowQuestion(ctx, a, id, question, m)
}

func (s *swapWorker) EndTurn(ctx context.Context, a cliowner.Account, id string) (cliworker.TurnEnd, error) {
	return s.w().EndTurn(ctx, a, id)
}

func (s *swapWorker) KnownTurns(ctx context.Context) ([]cliworker.KnownTurn, error) {
	return s.w().KnownTurns(ctx)
}

func (s *swapWorker) Permissions(ctx context.Context, a cliowner.Account, conversation int64) ([]cliworker.PermissionRequest, error) {
	return s.w().Permissions(ctx, a, conversation)
}

func (s *swapWorker) Answer(ctx context.Context, a cliowner.Account, conversation int64, id string, allow bool) error {
	return s.w().Answer(ctx, a, conversation, id, allow)
}

func TestAWorkerIsSwappedOnlyBeforeTheFirstLogin(t *testing.T) {
	e := newEnv(t, Local, nil)
	if !e.canSwap() {
		t.Fatal("a service nobody has logged in to can't be swapped")
	}
	first := e.swappable()
	if e.swappable() != first {
		t.Error("a second call made a second swap")
	}
	owner, _ := e.setup()
	owner.connect(cliworker.Claude)
	if e.canSwap() {
		t.Error("a service with a login's watcher can still be swapped")
	}
	if e.swappable() != first {
		t.Error("a call after a login made another swap")
	}
}

func (s *swapWorker) openCode() (OpenCodeWorker, error) {
	w, ok := s.w().(OpenCodeWorker)
	if !ok {
		return nil, cliworker.ErrUnavailable
	}
	return w, nil
}

func (s *swapWorker) OpenCodeInstalled() (bool, error) {
	w, ok := s.w().(OpenCodeWorker)
	if !ok {
		return false, nil
	}
	return w.OpenCodeInstalled()
}

func (s *swapWorker) OpenCodeStatus(ctx context.Context, a cliowner.Account, slot cliworker.Slot) (cliworker.AuthStatus, error) {
	w, err := s.openCode()
	if err != nil {
		return cliworker.AuthStatus{}, err
	}
	return w.OpenCodeStatus(ctx, a, slot)
}

func (s *swapWorker) ImportOpenCodeKey(ctx context.Context, a cliowner.Account, slot cliworker.Slot, key string) error {
	w, err := s.openCode()
	if err != nil {
		return err
	}
	return w.ImportOpenCodeKey(ctx, a, slot, key)
}

func (s *swapWorker) RemoveOpenCodeSlot(ctx context.Context, a cliowner.Account, slot cliworker.Slot) (bool, error) {
	w, err := s.openCode()
	if err != nil {
		return false, err
	}
	return w.RemoveOpenCodeSlot(ctx, a, slot)
}
