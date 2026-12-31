//go:build unix

package cliaccounts

import (
	"context"
	"net/http"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/instancelimits"
	"taskto.ai/taskto/internal/routines"
)

func (e *routineEnv) owedStops() int {
	e.t.Helper()
	var n int
	if err := e.db.QueryRow(`SELECT count(*) FROM unattended_turns WHERE state <> 'ended' AND stop_reason <> ''`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *routineEnv) working() assistantChat {
	e.t.Helper()
	chat := e.startRun()
	clitest.WriteScenario(e.t, e.claudeConfig(), clitest.Scenario{SleepMS: 60_000})
	e.running(chat, e.turnBody("a"))()
	return chat
}

func (e *routineEnv) stoppedForGood(chat assistantChat) {
	e.t.Helper()
	eventually(e.t, "the turn was not stopped", func() bool {
		if err := e.svc.FollowUnattended(e.t.Context()); err != nil {
			e.t.Fatal(err)
		}
		return e.over(chat, "a") && e.owedStops() == 0
	})
	eventually(e.t, "the worker's slot was not freed", func() bool { return e.worker.Occupancy().Running == 0 })
}

func TestAStopOwedDuringAnOutageIsConfirmedOnceTheWorkerIsBack(t *testing.T) {
	for _, restarted := range []bool{false, true} {
		t.Run(map[bool]string{false: "same server", true: "after a restart"}[restarted], func(t *testing.T) {
			e := newRoutineEnv(t)
			chat := e.working()
			e.swap.use(downWorker{LocalWorker(e.worker)})
			e.ahead.Store(int64(31 * time.Minute))
			e.due()
			if got := e.state(); got != "failed routine_timed_out" {
				t.Fatalf("run = %s", got)
			}
			if err := e.svc.FollowUnattended(t.Context()); err == nil || e.owedStops() != 1 || e.over(chat, "a") {
				t.Fatalf("during the outage: %v, %d owed", err, e.owedStops())
			}
			if restarted {
				e.svc.mu.Lock()
				clear(e.svc.stops)
				e.svc.mu.Unlock()
			}
			e.swap.use(LocalWorker(e.worker))
			e.stoppedForGood(chat)
		})
	}
}

func TestADisabledOwnersRoutineTurnIsStopped(t *testing.T) {
	e := newRoutineEnv(t)
	chat := e.working()
	e.exec(`UPDATE users SET disabled_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, e.owner.id)
	e.stoppedForGood(chat)
}

func (e *routineEnv) limitInstance(n int) *instancelimits.Counter {
	c := instancelimits.NewCounter(instancelimits.Turns)
	c.SetLimit(n)
	e.svc.SetBudgets(budgets.LimitTurns(nil, c))
	return c
}

func TestARoutineWaitsForAFullInstance(t *testing.T) {
	every := slotEvery
	slotEvery = 10 * time.Millisecond
	t.Cleanup(func() { slotEvery = every })
	for name, tc := range map[string]struct {
		while func(*routineEnv, func())
		want  cliworker.Status
		runs  int
	}{
		"until a slot frees": {want: cliworker.StatusOK, runs: 1, while: func(_ *routineEnv, free func()) { free() }},
		"until it is refused": {want: cliworker.StatusFailed, while: func(e *routineEnv, _ func()) {
			yes := true
			e.savePolicy(func(u *agentpolicy.Update) { u.DenyPersonalCLILogins = &yes })
		}},
		"until the run's time is up": {want: cliworker.StatusFailed, while: func(e *routineEnv, free func()) {
			e.ahead.Store(int64(routines.RunLimit + time.Minute))
			free()
		}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newRoutineEnv(t)
			free, err := e.limitInstance(1).Acquire()
			if err != nil {
				t.Fatal(err)
			}
			chat := e.startRun()
			ended := make(chan cliworker.Event, 1)
			go func() {
				_, events, _ := e.call(t.Context(), chat.capability, "/cli/turn", e.turnBody("a"))
				ended <- append([]cliworker.Event{{}}, events...)[len(events)]
			}()
			select {
			case d := <-ended:
				t.Fatalf("it did not wait: %+v", d)
			case <-time.After(300 * time.Millisecond):
			}
			if n, state := e.claudeRuns(), e.state(); n != 0 || state != "running" {
				t.Fatalf("%d runs, the run is %s", n, state)
			}
			tc.while(e, free)
			select {
			case d := <-ended:
				if d.Status != tc.want || d.EffectsUnknown || e.claudeRuns() != tc.runs {
					t.Fatalf("done = %+v after %d runs", d, e.claudeRuns())
				}
			case <-time.After(20 * time.Second):
				t.Fatal("it waited on")
			}
		})
	}
}

func TestARoutinesTurnKeepsItsInstanceSlotAcrossDisconnectsAndRestarts(t *testing.T) {
	e := newRoutineEnv(t)
	slots := e.limitInstance(1)
	chat := e.startRun()
	body := e.turnBody("a")
	clitest.WriteScenario(t, e.claudeConfig(), clitest.Scenario{SleepMS: 60_000})
	e.running(chat, body)()
	if n := slots.Held(); n != 1 {
		t.Fatalf("%d slots held after a disconnect", n)
	}
	ctx, cancel := context.WithCancel(t.Context())
	again := make(chan struct{})
	body.Replay = true
	go func() {
		defer close(again)
		_, _, _ = e.call(ctx, chat.capability, "/cli/turn", body)
	}()
	time.Sleep(200 * time.Millisecond)
	if n := slots.Held(); n != 1 {
		t.Fatalf("%d slots held after coming back", n)
	}
	cancel()
	<-again
	e.svc.mu.Lock()
	clear(e.svc.holds)
	e.svc.mu.Unlock()
	fresh := e.limitInstance(1)
	ended := make(chan int, 1)
	go func() {
		code, _, _ := e.call(t.Context(), chat.capability, "/cli/turn", body)
		ended <- code
	}()
	eventually(t, "a restarted server did not count the turn", func() bool { return fresh.Held() == 1 })
	e.worker.Stop(e.turnID(chat, "a"))
	if code := <-ended; code != http.StatusOK {
		t.Fatalf("turn = %d", code)
	}
	eventually(t, "the slots were not given back", func() bool { return fresh.Held() == 0 })
}
