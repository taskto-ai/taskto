//go:build unix

package cliaccounts

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/routines"
)

func (it *routineIT) waitsForLimits() {
	it.t.Helper()
	it.routines.SetLimits(RoutineLimit)
	it.routines.SetSpaces(it.svc.RoutineSpaces)
	it.svc.SetLimitWaits(it.convs)
	if err := it.convs.EnableSettling(it.sch); err != nil {
		it.t.Fatal(err)
	}
	it.serve()
	it.exec(`INSERT INTO cli_switching (user_id, wait_for_limit) VALUES (?, 1) ON CONFLICT (user_id) DO UPDATE SET wait_for_limit = 1`, it.owner.id)
}

func (it *routineIT) meetsLimit() assistantChat {
	it.t.Helper()
	chat := it.startRun()
	it.exec(`UPDATE routines SET paused_at = NULL WHERE id = ?`, it.routine)
	eventually(it.t, "the run doesn't wait for the limit", func() bool {
		it.ahead.Add(int64(31 * time.Second))
		it.due()
		return it.waitReason() == routines.WaitLimit || it.state() != "running"
	})
	if got := it.state(); got != "running" {
		it.t.Fatalf("run = %q", got)
	}
	return chat
}

func (it *routineIT) limitResets() {
	it.t.Helper()
	it.exec(`UPDATE cli_accounts SET limits = '[]', limits_at = NULL WHERE user_id = ?`, it.owner.id)
	it.ahead.Add(int64(61 * time.Minute))
}

func (it *routineIT) attempts() int {
	it.t.Helper()
	var n int
	if err := it.db.QueryRow(`SELECT count(*) FROM unattended_turns WHERE kind = 'routine' AND launches > 0`).Scan(&n); err != nil {
		it.t.Fatal(err)
	}
	return n
}

var limitedScenario = clitest.Scenario{RejectedWindow: "five_hour", SaidBeforeFail: "half of it is done", Fail: "You've hit your limit · resets 3pm"}

func TestRealAgentGoesOnInTheSameSessionWhenTheLimitResets(t *testing.T) {
	it := newRoutineIT(t)
	it.waitsForLimits()
	clitest.WriteScenario(t, it.claudeConfig(), limitedScenario)
	it.meetsLimit()
	if n := it.claudeRuns(); n != 1 {
		t.Fatalf("the CLI ran %d times before the reset", n)
	}
	clitest.WriteScenario(t, it.claudeConfig(), clitest.Scenario{})
	it.limitResets()
	it.ends("done")
	calls := turnCalls(t, it.claudeConfig())
	if len(calls) != 2 || it.attempts() != 2 {
		t.Fatalf("%d calls, %d attempts", len(calls), it.attempts())
	}
	session := calls[0].Args[slices.Index(calls[0].Args, "--session-id")+1]
	if i := slices.Index(calls[1].Args, "--resume"); i < 0 || calls[1].Args[i+1] != session {
		t.Fatalf("the first session is %s, the second call was %q", session, calls[1].Args)
	}
	for _, want := range []string{"Check what it already did before repeating any work", "fix it", "half of it is done"} {
		if !strings.Contains(calls[1].Prompt, want) {
			t.Fatalf("the agent wasn't told %q: %q", want, calls[1].Prompt)
		}
	}
}

func TestRealAgentWaitsAgainWhenTheLimitIsMetTwice(t *testing.T) {
	it := newRoutineIT(t)
	it.waitsForLimits()
	clitest.WriteScenario(t, it.claudeConfig(), limitedScenario)
	it.meetsLimit()
	it.limitResets()
	eventually(t, "the run did not wait again", func() bool {
		it.ahead.Add(int64(31 * time.Second))
		it.due()
		return it.claudeRuns() == 2 && it.waitReason() == routines.WaitLimit
	})
	clitest.WriteScenario(t, it.claudeConfig(), clitest.Scenario{})
	it.limitResets()
	it.ends("done")
	if n := it.claudeRuns(); n != 3 {
		t.Fatalf("the CLI ran %d times", n)
	}
}

func TestRealAgentEndsALimitedRunWhoseSessionIsGone(t *testing.T) {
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
			it.waitsForLimits()
			clitest.WriteScenario(t, it.claudeConfig(), limitedScenario)
			it.meetsLimit()
			clitest.WriteScenario(t, it.claudeConfig(), clitest.Scenario{})
			lose(it)
			it.limitResets()
			it.ends("failed routine_effects_unknown")
			for _, c := range turnCalls(t, it.claudeConfig())[1:] {
				if !slices.Contains(c.Args, "--resume") {
					t.Fatalf("the work was sent to a new session: %q", c.Args)
				}
			}
		})
	}
}

func TestRealAgentStartedAgainDuringAWaitGoesOnOnce(t *testing.T) {
	it := newRoutineIT(t)
	it.waitsForLimits()
	clitest.WriteScenario(t, it.claudeConfig(), limitedScenario)
	it.meetsLimit()
	it.stop()
	it.restartWorker()
	it.startSidecar()
	clitest.WriteScenario(t, it.claudeConfig(), clitest.Scenario{})
	it.limitResets()
	it.ends("done")
	if n := it.claudeRuns(); n != 2 {
		t.Fatalf("the CLI ran %d times", n)
	}
}

func TestRealAgentTurnThatArrivesBeforeItsSendingIsRecordedIsTheNextAttempt(t *testing.T) {
	it := newRoutineIT(t)
	arrived := make(chan struct{})
	it.useRuntime(slowContinue{conversations.Client(it.client), func() {
		<-arrived
		eventually(t, "the turn didn't record its sending", func() bool { return it.attemptNumber() == 2 })
	}})
	it.waitsForLimits()
	clitest.WriteScenario(t, it.claudeConfig(), limitedScenario)
	it.meetsLimit()
	clitest.WriteScenario(t, it.claudeConfig(), clitest.Scenario{})
	var once sync.Once
	it.sent = func(turnRequest) {
		if n := it.attemptNumber(); n != 1 {
			t.Errorf("the sending was recorded as attempt %d before the turn arrived", n)
		}
		once.Do(func() { close(arrived) })
	}
	it.limitResets()
	it.ends("done")
	if n := it.claudeRuns(); n != 2 {
		t.Fatalf("the CLI ran %d times", n)
	}
}

type slowContinue struct {
	conversations.Runtime
	answers func()
}

func (s slowContinue) Continue(ctx context.Context, conversation int64, attempt string, revision int64, model agentrt.ModelRef, after int64, opts ...agentrt.ContinueOption) (int64, agentrt.ModelRef, error) {
	sub, now, err := s.Runtime.Continue(ctx, conversation, attempt, revision, model, after, opts...)
	s.answers()
	return sub, now, err
}

func (it *routineIT) attemptNumber() int {
	it.t.Helper()
	var n int
	if err := it.db.QueryRow(`SELECT attempt FROM routine_runs WHERE id = ?`, it.run).Scan(&n); err != nil {
		it.t.Error(err)
	}
	return n
}

func TestRealAgentEndsAWaitTheOwnerStops(t *testing.T) {
	it := newRoutineIT(t)
	it.waitsForLimits()
	clitest.WriteScenario(t, it.claudeConfig(), limitedScenario)
	it.meetsLimit()
	it.exec(`UPDATE conversations SET routine_interrupted = 1`)
	it.limitResets()
	it.ends("failed routine_stopped")
	if n := it.claudeRuns(); n != 1 {
		t.Fatalf("the CLI ran %d times", n)
	}
}

func TestRealAgentNeverWaitsForALimitThatDidNotEndTheTurn(t *testing.T) {
	it := newRoutineIT(t)
	it.waitsForLimits()
	clitest.WriteScenario(t, it.claudeConfig(), clitest.Scenario{RejectedWindow: "five_hour", SaidBeforeFail: "half of it is done", Fail: "unrelated disk failure", FailWithUsage: true})
	it.startRun()
	it.exec(`UPDATE routines SET paused_at = NULL WHERE id = ?`, it.routine)
	it.ends("failed routine_run_failed")
	if n := it.claudeRuns(); n != 1 {
		t.Fatalf("the CLI ran %d times", n)
	}
}

func TestRealAgentIsSentTheRequestUnchangedWhenTheLimitWasKnownBeforeItStarted(t *testing.T) {
	it := newRoutineIT(t)
	it.waitsForLimits()
	it.exec(`UPDATE cli_accounts SET limits = '[{"window":"five_hour","status":"rejected"}]', limits_at = ? WHERE user_id = ?`, time.Now().UTC().Format(time.RFC3339Nano), it.owner.id)
	it.meetsLimit()
	if n := it.claudeRuns(); n != 0 {
		t.Fatalf("the CLI ran %d times before the reset", n)
	}
	it.limitResets()
	it.ends("done")
	calls := turnCalls(t, it.claudeConfig())
	if len(calls) != 1 || !strings.Contains(calls[0].Prompt, "fix it") || strings.Contains(calls[0].Prompt, "Check what it already did") {
		t.Fatalf("calls = %+v", calls)
	}
}
