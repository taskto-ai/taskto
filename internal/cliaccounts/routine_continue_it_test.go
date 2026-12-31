//go:build unix

package cliaccounts

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func (it *routineIT) goesOnByOwner() error {
	_, err := it.routines.Continue(it.t.Context(), it.ws, it.owner.id, it.routine, it.run, it.attemptNumber(), func(context.Context, *sql.Tx) error { return nil })
	return err
}

func (it *routineIT) expiresUnanswered() assistantChat {
	it.t.Helper()
	it.waitsForLimits()
	it.restartWorkerWith(func(c *cliworker.Config) { c.AskTimeout = 2 * time.Second })
	chat, _ := it.waitsForAnswer()
	it.ends("failed routine_approval_expired")
	it.freed()
	return chat
}

func (it *routineIT) sameSession() {
	it.t.Helper()
	calls := turnCalls(it.t, it.claudeConfig())
	session := calls[0].Args[slices.Index(calls[0].Args, "--session-id")+1]
	for _, c := range calls[1:] {
		if i := slices.Index(c.Args, "--resume"); i < 0 || c.Args[i+1] != session {
			it.t.Fatalf("the first session is %s, a later call was %q", session, c.Args)
		}
	}
}

func TestRealAgentGoesOnFromAnExpiredRunAndAsksAgain(t *testing.T) {
	for name, restart := range map[string]bool{"at once": false, "after a restart": true} {
		t.Run(name, func(t *testing.T) {
			it := newRoutineIT(t)
			chat := it.expiresUnanswered()
			if restart {
				it.stop()
				it.restartWorker()
				it.startSidecar()
			}
			review, err := it.routines.Review(t.Context(), it.ws, it.owner.id, it.routine, it.run)
			if err != nil || review.Refusal != nil || !review.Unanswered || len(review.Asked) != 1 || !strings.Contains(review.Asked[0].Input, "echo ran >> effects") {
				t.Fatalf("review = %+v, %v", review, err)
			}
			if err := it.goesOnByOwner(); err != nil {
				t.Fatal(err)
			}
			q := it.question(chat)
			if n := it.effectCount(); n != 0 {
				t.Fatalf("%d effects before the new answer", n)
			}
			if err := it.svc.Answer(t.Context(), it.owner.id, chat.id, q.ID, true); err != nil {
				t.Fatal(err)
			}
			it.ends("done")
			if runs, effects := it.claudeRuns(), it.effectCount(); runs != 2 || effects != 1 || it.attempts() != 2 {
				t.Fatalf("the CLI ran %d times with %d effects in %d attempts", runs, effects, it.attempts())
			}
			it.sameSession()
			calls := turnCalls(t, it.claudeConfig())
			for _, want := range []string{"No answer to an earlier question counts", "fix it"} {
				if !strings.Contains(calls[1].Prompt, want) {
					t.Fatalf("the agent wasn't told %q: %q", want, calls[1].Prompt)
				}
			}
		})
	}
}

func TestRealAgentCanExpireAndGoOnMoreThanOnce(t *testing.T) {
	it := newRoutineIT(t)
	it.expiresUnanswered()
	if err := it.goesOnByOwner(); err != nil {
		t.Fatal(err)
	}
	it.ends("failed routine_approval_expired")
	it.freed()
	clitest.WriteScenario(t, it.claudeConfig(), clitest.Scenario{})
	if err := it.goesOnByOwner(); err != nil {
		t.Fatal(err)
	}
	it.ends("done")
	if n := it.claudeRuns(); n != 3 || it.attempts() != 3 {
		t.Fatalf("the CLI ran %d times in %d attempts", n, it.attempts())
	}
	it.sameSession()
}

func TestRealAgentGoesOnFromARunWithUnknownEffects(t *testing.T) {
	it := newRoutineIT(t)
	it.waitsForLimits()
	it.sideEffect(60_000)
	it.stop()
	it.restartWorker()
	clitest.WriteScenario(t, it.claudeConfig(), clitest.Scenario{})
	it.startSidecar()
	it.ends("failed routine_effects_unknown")
	it.freed()
	if err := it.goesOnByOwner(); err != nil {
		t.Fatal(err)
	}
	it.ends("done")
	if runs, effects := it.claudeRuns(), it.effectCount(); runs != 2 || effects != 1 {
		t.Fatalf("the CLI ran %d times with %d effects", runs, effects)
	}
	it.sameSession()
}

func TestRealAgentDoesNotGoOnInANewSession(t *testing.T) {
	for name, lose := range map[string]func(it *routineIT){
		"the server forgot it": func(it *routineIT) { it.exec(`DELETE FROM cli_sessions`) },
		"the CLI lost it": func(it *routineIT) {
			files, err := filepath.Glob(filepath.Join(it.claudeConfig(), "sessions", "*"))
			if err != nil || len(files) == 0 {
				it.t.Fatalf("no session to lose: %v", err)
			}
			for _, f := range files {
				if err := os.Remove(f); err != nil {
					it.t.Fatal(err)
				}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			it := newRoutineIT(t)
			it.expiresUnanswered()
			clitest.WriteScenario(t, it.claudeConfig(), clitest.Scenario{})
			lose(it)
			if err := it.goesOnByOwner(); err != nil {
				t.Fatal(err)
			}
			it.ends("failed routine_session_lost")
			if n := it.effectCount(); n != 0 {
				t.Fatalf("%d effects", n)
			}
			it.sameSession()
		})
	}
}
