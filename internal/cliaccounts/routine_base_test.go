//go:build unix

package cliaccounts

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/routines"
)

func routineWithdrawals() map[string]func(*routineEnv) {
	title := "Another"
	return map[string]func(*routineEnv){
		"the routine is edited": func(e *routineEnv) {
			if _, err := e.routines.Update(context.Background(), e.ws, e.owner.id, e.routine, routines.Patch{Title: &title}); err != nil {
				e.t.Error(err)
			}
		},
		"an admin turns it off": func(e *routineEnv) {
			e.exec(`UPDATE routines SET paused_at = '2026-01-01T00:00:00.000Z', paused_reason = 'admin' WHERE id = ?`, e.routine)
		},
		"the run's time is up": func(e *routineEnv) { e.ahead.Store(int64(routines.RunLimit + time.Minute)) },
		"the routine is deleted": func(e *routineEnv) {
			if err := e.routines.Delete(context.Background(), e.ws, e.owner.id, e.routine); err != nil {
				e.t.Error(err)
			}
		},
	}
}

func (e *routineEnv) relayed() *relayWorker {
	r := &relayWorker{Worker: LocalWorker(e.worker)}
	e.swap.use(r)
	return r
}

func TestARoutineWithdrawnOnTheWayToTheWorkerNeverStarts(t *testing.T) {
	for name, withdraw := range routineWithdrawals() {
		t.Run(name, func(t *testing.T) {
			e := newRoutineEnv(t)
			relay := e.relayed()
			chat := e.startRun()
			relay.onStart = func() { withdraw(e) }
			if d := e.attempt(chat, e.turnBody("a")); d.Status == cliworker.StatusOK {
				t.Fatalf("done = %+v", d)
			}
			if n := e.claudeRuns(); n != 0 {
				t.Fatalf("the CLI ran %d times", n)
			}
		})
	}
}

func TestAnAnswerIsRefusedOnceTheRoutineMayNotRun(t *testing.T) {
	for name, withdraw := range routineWithdrawals() {
		t.Run(name, func(t *testing.T) {
			e := newRoutineEnv(t)
			chat := e.startRun()
			effects := t.TempDir() + "/effects"
			clitest.WriteScenario(t, e.claudeConfig(), clitest.Scenario{Tool: &clitest.ToolUse{Name: "Bash", Input: map[string]any{"command": "true"}, AppendsTo: effects}})
			ended := make(chan cliworker.Event, 1)
			go func() { ended <- e.attempt(chat, e.turnBody("a")) }()
			q := e.question(chat)
			withdraw(e)
			if err := e.svc.Answer(t.Context(), e.owner.id, chat.id, q.ID, true); !errors.Is(err, cliworker.ErrNoPermission) {
				t.Fatalf("answer = %v", err)
			}
			if d := <-ended; d.Status == cliworker.StatusOK {
				t.Fatalf("done = %+v", d)
			}
			if ran := readOr(effects); ran != "" {
				t.Fatalf("the refused tool ran: %q", ran)
			}
		})
	}
}

func TestARoutinesSubmissionNeverRunsAgainUnderAnotherTurn(t *testing.T) {
	for name, replay := range map[string]bool{"sent again": false, "replayed": true} {
		t.Run(name, func(t *testing.T) {
			e := newRoutineEnv(t)
			chat := e.startRun()
			first := e.turnBody("a")
			first.Inputs = []int64{e.submission()}
			if d := e.attempt(chat, first); d.Status != cliworker.StatusOK {
				t.Fatalf("done = %+v", d)
			}
			again := e.turnBody("b")
			again.Inputs, again.Replay = first.Inputs, replay
			if d := e.attempt(chat, again); d.Status == cliworker.StatusOK {
				t.Errorf("the same submission ran again: %+v", d)
			}
			if n := e.claudeRuns(); n != 1 {
				t.Fatalf("one submission ran the CLI %d times", n)
			}
		})
	}
}

func (e *routineEnv) submission() (id int64) {
	e.t.Helper()
	if err := e.db.QueryRow(`SELECT submission_id FROM routine_runs WHERE id = ?`, e.run).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func readOr(path string) string {
	b, _ := os.ReadFile(path)
	return string(b)
}

func TestEverySubmissionOfARoutineIsMarkedAsUnattended(t *testing.T) {
	e := newRoutineEnv(t)
	e.startRun()
	e.exec(`UPDATE routine_runs SET state = 'done'`)
	no := false
	if _, err := e.routines.Update(t.Context(), e.ws, e.owner.id, e.routine, routines.Patch{Paused: &no}); err != nil {
		t.Fatal(err)
	}
	e.ahead.Store(int64(8 * 24 * time.Hour))
	e.due()
	var scheduled int
	if err := e.db.QueryRow(`SELECT count(*) FROM routine_runs WHERE occurrence NOT LIKE 'manual:%' AND state = 'running'`).Scan(&scheduled); err != nil || scheduled != 1 {
		t.Fatalf("%d scheduled runs, %v", scheduled, err)
	}
	e.rt.mu.Lock()
	defer e.rt.mu.Unlock()
	if len(e.rt.sent) != 2 {
		t.Fatalf("%d submissions, want Run now's and the scheduled run's", len(e.rt.sent))
	}
	for _, sent := range e.rt.sent {
		if !sent.in.Unattended {
			t.Errorf("a routine's submission is not marked: %+v", sent.in)
		}
	}
}
