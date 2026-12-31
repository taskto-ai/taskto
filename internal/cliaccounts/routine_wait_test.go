//go:build unix

package cliaccounts

import (
	"context"
	"errors"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/routines"
)

type waitsOf struct{ s *Service }

func (w waitsOf) RoutineWait(ctx context.Context, user int64, turn string) (routines.Wait, error) {
	wait, err := w.s.RoutineWait(ctx, user, turn)
	out := routines.Wait{Since: wait.Since, Until: wait.Until, Waited: time.Duration(wait.WaitedMS) * time.Millisecond, Expired: wait.Expired}
	for _, q := range wait.Asked {
		out.Asked = append(out.Asked, routines.Question{Tool: q.Tool, Kind: string(q.Kind), Input: q.Input, InputCut: q.InputCut})
	}
	return out, err
}

func (e *routineEnv) waitReason() string {
	e.t.Helper()
	var reason string
	if err := e.db.QueryRow(`SELECT wait_reason FROM routine_runs WHERE id = ?`, e.run).Scan(&reason); err != nil {
		e.t.Fatal(err)
	}
	return reason
}

type askedRun struct {
	chat  assistantChat
	q     cliworker.PermissionRequest
	ended chan cliworker.Event
}

func (e *routineEnv) asks() askedRun {
	e.t.Helper()
	e.routines.SetWaits(waitsOf{e.svc})
	clitest.WriteScenario(e.t, e.claudeConfig(), clitest.Scenario{Tool: &clitest.ToolUse{Name: "Bash", Input: map[string]any{"command": "touch proof.txt"}}})
	a := askedRun{chat: e.startRun(), ended: make(chan cliworker.Event, 1)}
	go func() {
		_, events, _ := e.call(context.Background(), a.chat.capability, "/cli/turn", e.turnBody("a"))
		if len(events) > 0 {
			a.ended <- events[len(events)-1]
		}
		close(a.ended)
	}()
	a.q = e.question(a.chat)
	eventually(e.t, "the run doesn't say that it waits", func() bool { return e.waitReason() == routines.WaitApproval })
	return a
}

func (e *routineEnv) freed() {
	e.t.Helper()
	eventually(e.t, "the worker's slot was not freed", func() bool { return e.worker.Occupancy().Running == 0 })
}

func TestARoutineSaysThatItWaitsAndGoesOnWithTheAnswer(t *testing.T) {
	e := newRoutineEnv(t)
	a := e.asks()
	if a.q.ExpiresAt == nil || time.Until(*a.q.ExpiresAt) < 30*time.Minute {
		t.Fatalf("question = %+v", a.q)
	}
	if err := e.svc.Answer(t.Context(), e.owner.id, a.chat.id, a.q.ID, true); err != nil {
		t.Fatal(err)
	}
	if d := <-a.ended; d.Status != cliworker.StatusOK || d.ApprovalExpired {
		t.Fatalf("done = %+v", d)
	}
}

func TestAnAnswerForARoutineCountsOnlyWhileTheRunIsAllowed(t *testing.T) {
	title := "Another"
	for name, change := range map[string]func(*routineEnv){
		"edited": func(e *routineEnv) {
			if _, err := e.routines.Update(e.t.Context(), e.ws, e.owner.id, e.routine, routines.Patch{Title: &title}); err != nil {
				e.t.Fatal(err)
			}
		},
		"run ended": func(e *routineEnv) { e.exec(`UPDATE routine_runs SET state = 'failed' WHERE id = ?`, e.run) },
	} {
		t.Run(name, func(t *testing.T) {
			e := newRoutineEnv(t)
			a := e.asks()
			change(e)
			if err := e.svc.Answer(t.Context(), e.owner.id, a.chat.id, a.q.ID, true); !errors.Is(err, cliworker.ErrNoPermission) {
				t.Fatalf("answer = %v", err)
			}
			if err := e.svc.FollowUnattended(t.Context()); err != nil {
				t.Fatal(err)
			}
			if d := <-a.ended; d.Status == cliworker.StatusOK {
				t.Fatalf("done = %+v", d)
			}
			e.freed()
		})
	}
}

func TestADisabledOwnersWaitingRoutineIsStopped(t *testing.T) {
	e := newRoutineEnv(t)
	a := e.asks()
	e.exec(`UPDATE users SET disabled_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, e.owner.id)
	if err := e.svc.Answer(t.Context(), e.owner.id, a.chat.id, a.q.ID, true); !errors.Is(err, cliworker.ErrNoPermission) {
		t.Fatalf("answer = %v", err)
	}
	e.stoppedForGood(a.chat)
	if d := <-a.ended; d.Status == cliworker.StatusOK || d.ApprovalExpired {
		t.Fatalf("done = %+v", d)
	}
}

func TestOnlyTheOwnerAnswersARoutinesQuestion(t *testing.T) {
	e := newRoutineEnv(t)
	a := e.asks()
	if err := e.svc.Answer(t.Context(), e.owner.id+1000, a.chat.id, a.q.ID, true); err == nil {
		t.Fatalf("another person's answer = %v", err)
	}
	if err := e.svc.Answer(t.Context(), e.owner.id, a.chat.id, "0000000000000000", true); !errors.Is(err, cliworker.ErrNoPermission) {
		t.Fatalf("an answer to another question = %v", err)
	}
	if still := e.question(a.chat); still.ID != a.q.ID || e.waitReason() != routines.WaitApproval {
		t.Fatalf("question = %+v", still)
	}
}

type unfoundTurns struct {
	Worker
	why error
}

func (w unfoundTurns) FindTurn(cliowner.Account, string) (Turn, error) { return nil, w.why }

func TestAnUnknownTurnIsNotTheEndOfAWait(t *testing.T) {
	for name, c := range map[string]struct{ why, want error }{
		"unknown":     {cliworker.ErrNotFound, errWaitUnknown},
		"unreachable": {cliworker.ErrUnreachable, cliworker.ErrUnreachable},
	} {
		t.Run(name, func(t *testing.T) {
			e := newRoutineEnv(t)
			a := e.asks()
			e.swap.use(unfoundTurns{LocalWorker(e.worker), c.why})
			if _, err := e.svc.RoutineWait(t.Context(), e.owner.id, e.turnID(a.chat, "a")); !errors.Is(err, c.want) {
				t.Fatalf("wait = %v", err)
			}
			e.ahead.Store(int64(time.Minute))
			e.due()
			if state, reason := e.state(), e.waitReason(); state != "running" || reason != routines.WaitApproval {
				t.Fatalf("the run is %s and waits for %q", state, reason)
			}
			e.swap.use(LocalWorker(e.worker))
			if err := e.svc.Answer(t.Context(), e.owner.id, a.chat.id, a.q.ID, true); err != nil {
				t.Fatal(err)
			}
			if d := <-a.ended; d.Status != cliworker.StatusOK {
				t.Fatalf("done = %+v", d)
			}
		})
	}
}

func TestAWaitOfATurnThatARestartedWorkerLostEndsAsUnknown(t *testing.T) {
	e := newRoutineEnv(t)
	e.asks()
	e.swap.use(downWorker{LocalWorker(e.worker)})
	e.restartWorker()
	eventually(t, "the lost turn was never settled", func() bool {
		return e.svc.FollowUnattended(t.Context()) == nil && e.state() == "running routine_effects_unknown"
	})
	e.ahead.Store(int64(time.Minute))
	e.due()
	if state, reason := e.state(), e.waitReason(); state != "failed routine_effects_unknown" || reason != "" {
		t.Fatalf("the run is %s and waits for %q", state, reason)
	}
}

func TestAnExpiredQuestionIsKnownFromTheWorkersEndedTurn(t *testing.T) {
	e := newRoutineEnv(t)
	e.restartWorkerWith(func(c *cliworker.Config) { c.AskTimeout = 100 * time.Millisecond })
	e.routines.SetWaits(waitsOf{e.svc})
	clitest.WriteScenario(t, e.claudeConfig(), clitest.Scenario{Tool: &clitest.ToolUse{Name: "Bash", Input: map[string]any{"command": "touch proof.txt"}}})
	chat := e.startRun()
	if d := e.attempt(chat, e.turnBody("a")); !d.ApprovalExpired {
		t.Fatalf("done = %+v", d)
	}
	if w, err := e.svc.RoutineWait(t.Context(), e.owner.id, e.turnID(chat, "a")); err != nil || !w.Expired || w.Since != nil {
		t.Fatalf("wait = %+v, %v", w, err)
	}
}

func TestAWaitThatWasNotSavedYetCostsTheRunNothing(t *testing.T) {
	e := newRoutineEnv(t)
	a := e.asks()
	unsaved := func() {
		e.exec(`UPDATE routine_runs SET wait_reason = '', wait_until = NULL WHERE id = ?`, e.run)
	}
	e.ahead.Store(int64(routines.RunLimit + time.Minute))
	unsaved()
	if err := e.svc.FollowUnattended(t.Context()); err != nil || e.owedStops() != 0 {
		t.Fatalf("a run that waits was stopped: %v, %d owed", err, e.owedStops())
	}
	unsaved()
	if err := e.svc.Answer(t.Context(), e.owner.id, a.chat.id, a.q.ID, true); err != nil {
		t.Fatalf("answer = %v", err)
	}
	if d := <-a.ended; d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
}
