//go:build unix

package cliaccounts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/routines"
)

type routineIT struct {
	*routineEnv
	dir    string
	client *agentrt.Client
	stop   func()
	sent   func(turnRequest)
}

func newRoutineIT(t *testing.T) *routineIT {
	t.Helper()
	if os.Getenv("TASKTO_AGENT_IT") != "1" {
		t.Skip("requires built sidecar")
	}
	dir, err := os.MkdirTemp("", "routine-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	it := &routineIT{routineEnv: newRoutineEnv(t), dir: dir, client: agentrt.New(filepath.Join(dir, "agent.sock"))}
	it.useRuntime(conversations.Client(it.client))
	it.serve()
	it.svc.SetModelWriter(ModelWriter{Revision: func(ctx context.Context, id int64) (int64, error) {
		m, err := it.client.Model(ctx, id)
		return m.Revision, err
	}})
	l, err := net.Listen("unix", filepath.Join(dir, "tools.sock"))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(it.relay), ReadHeaderTimeout: time.Second}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	models := `{"providers":[{"id":"cli-claude","kind":"cli","name":"Claude Code","cli":"claude","models":[{"id":"default","name":"Default"}]},{"id":"script","kind":"script"}]}`
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(models), 0o600); err != nil {
		t.Fatal(err)
	}
	it.startSidecar()
	t.Cleanup(func() { it.stop() })
	return it
}

func (it *routineIT) startSidecar() {
	it.t.Helper()
	_ = os.Remove(filepath.Join(it.dir, "agent.sock"))
	cmd := exec.Command("node", "../../agent/dist/test-entry.js")
	cmd.Env = append(os.Environ(), "TASKTO_AGENT_PROVIDERS="+filepath.Join(it.dir, "models.json"), "TASKTO_AGENT_TOOLS_SOCKET="+filepath.Join(it.dir, "tools.sock"),
		"TASKTO_AGENT_DB="+filepath.Join(it.dir, "agent.db"), "TASKTO_AGENT_SOCKET="+filepath.Join(it.dir, "agent.sock"))
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		it.t.Fatal(err)
	}
	it.stop = func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }
	eventually(it.t, "sidecar did not start", func() bool { return it.client.Healthy(it.t.Context()) == nil })
}

func (it *routineIT) relay(w http.ResponseWriter, r *http.Request) {
	if it.sent != nil && r.URL.Path == "/cli/turn" {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			it.t.Error(err)
		}
		var req turnRequest
		if err := json.Unmarshal(body, &req); err != nil {
			it.t.Error(err)
		}
		it.sent(req)
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
	it.tools.ServeHTTP(w, r)
}

func (it *routineIT) ends(want string) {
	it.t.Helper()
	eventually(it.t, "the run did not end as "+want, func() bool {
		it.ahead.Add(int64(31 * time.Second))
		it.due()
		return !strings.HasPrefix(it.state(), "running")
	})
	if got := it.state(); got != want {
		it.t.Fatalf("run = %q, want %q", got, want)
	}
}

func (it *routineIT) sideEffect(sleep int) assistantChat {
	it.t.Helper()
	clitest.WriteScenario(it.t, it.claudeConfig(), clitest.Scenario{Tool: &clitest.ToolUse{Name: "Bash", Input: map[string]any{"command": "echo ran >> effects"}, AppendsTo: it.effects(), ThenSleepMS: sleep}})
	chat := it.startRun()
	q := it.question(chat)
	if err := it.svc.Answer(it.t.Context(), it.owner.id, chat.id, q.ID, true); err != nil {
		it.t.Fatal(err)
	}
	eventually(it.t, "the tool did not run", func() bool { return it.effectCount() == 1 })
	return chat
}

func (it *routineIT) effects() string { return filepath.Join(it.dir, "effects") }

func (it *routineIT) effectCount() int {
	b, _ := os.ReadFile(it.effects())
	return strings.Count(string(b), "ran")
}

func (it *routineIT) ranOnce() {
	it.t.Helper()
	if runs, effects := it.claudeRuns(), it.effectCount(); runs != 1 || effects != 1 {
		it.t.Fatalf("the CLI ran %d times with %d effects", runs, effects)
	}
}

func TestRealAgentRunsARoutineOnTheAcceptedLoginAndAsks(t *testing.T) {
	it := newRoutineIT(t)
	it.sideEffect(0)
	it.ends("done")
	calls := turnCalls(t, it.claudeConfig())
	if len(calls) != 1 || !strings.Contains(calls[0].Prompt, "fix it") {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestRealAgentNeverRepeatsARoutinesTurnLostInARestart(t *testing.T) {
	it := newRoutineIT(t)
	it.sideEffect(60_000)
	it.stop()
	it.restartWorker()
	clitest.WriteScenario(t, it.claudeConfig(), clitest.Scenario{Tool: &clitest.ToolUse{Name: "Read", AppendsTo: it.effects()}})
	it.startSidecar()
	it.ends("failed routine_effects_unknown")
	it.ranOnce()
}

func TestRealAgentSendsTheSameWorkAgainForATurnThatWasOnlyClaimed(t *testing.T) {
	it := newRoutineIT(t)
	sent := make(chan turnRequest, 8)
	it.sent = func(req turnRequest) { sent <- req }
	free, err := it.limitInstance(1).Acquire()
	if err != nil {
		t.Fatal(err)
	}
	it.startRun()
	first := <-sent
	claimed := func() (state string, launches int) {
		_ = it.db.QueryRow(`SELECT state, launches FROM unattended_turns WHERE kind = 'routine' AND item = CAST(? AS TEXT)`, it.run).Scan(&state, &launches)
		return state, launches
	}
	eventually(t, "the turn was not claimed", func() bool { state, _ := claimed(); return state == "claimed" })
	it.stop()
	it.startSidecar()
	again := <-sent
	if first.Turn != again.Turn || len(first.Inputs) == 0 || !slices.Equal(first.Inputs, again.Inputs) || first.Prompt != again.Prompt || !slices.Equal(first.History, again.History) {
		t.Fatalf("sent %+v, then %+v", first, again)
	}
	if state, launches := claimed(); state != "claimed" || launches != 0 {
		t.Fatalf("the turn is %s after %d launches", state, launches)
	}
	free()
	it.ends("done")
	if n := it.claudeRuns(); n != 1 {
		t.Fatalf("the CLI ran %d times", n)
	}
}

func (it *routineIT) useAnotherModel() {
	it.t.Helper()
	var agent int64
	if err := it.db.QueryRow(`SELECT c.agent_id FROM conversations c JOIN routine_runs rr ON rr.conversation_id = c.id WHERE rr.id = ?`, it.run).Scan(&agent); err != nil {
		it.t.Fatal(err)
	}
	now, err := it.client.Model(it.t.Context(), agent)
	if err != nil {
		it.t.Fatal(err)
	}
	if _, err := it.client.SetModel(it.t.Context(), agent, now.Revision, agentrt.ModelRef{Provider: "script", ModelID: "script-1"}); err != nil {
		it.t.Fatal(err)
	}
}

func (it *routineIT) settles() {
	it.t.Helper()
	var submission int64
	if err := it.db.QueryRow(`SELECT submission_id FROM routine_runs WHERE id = ?`, it.run).Scan(&submission); err != nil {
		it.t.Fatal(err)
	}
	eventually(it.t, "the agent runtime did not settle", func() bool {
		sub, err := it.client.Wait(it.t.Context(), submission)
		return err == nil && sub.Status != ""
	})
}

func TestRealAgentCountsARoutineAnotherModelAnsweredAfterTheLimitAsDone(t *testing.T) {
	for name, tc := range map[string]struct {
		switches bool
		want     string
	}{"another model answers": {true, "done"}, "it ends at the limit": {false, "failed routine_limit_reached"}} {
		t.Run(name, func(t *testing.T) {
			it := newRoutineIT(t)
			clitest.WriteScenario(t, it.claudeConfig(), clitest.Scenario{SleepMS: 2_000, RejectedWindow: "five_hour", Fail: "You've hit your limit · resets 3pm"})
			it.startRun()
			eventually(t, "the turn did not start", func() bool { return it.claudeRuns() == 1 })
			if tc.switches {
				it.useAnotherModel()
			}
			it.ends(tc.want)
		})
	}
}

func TestRealAgentFailsARoutineAnotherModelAnsweredBeforeTheCodingAgentStarted(t *testing.T) {
	it := newRoutineIT(t)
	asked, goOn := make(chan struct{}), make(chan struct{})
	var once sync.Once
	it.sent = func(turnRequest) {
		once.Do(func() {
			close(asked)
			<-goOn
		})
	}
	it.startRun()
	<-asked
	it.useAnotherModel()
	if _, err := it.db.Exec(`UPDATE cli_accounts SET limits = '[{"window":"five_hour","status":"rejected"}]', limits_at = ? WHERE user_id = ?`, time.Now().UTC().Format(time.RFC3339Nano), it.owner.id); err != nil {
		t.Fatal(err)
	}
	close(goOn)
	it.settles()
	it.ends("failed routine_run_failed")
	if n := it.claudeRuns(); n != 0 {
		t.Fatalf("the CLI ran %d times", n)
	}
}

func TestRealAgentFollowsARoutinesTurnTheWorkerStillKnows(t *testing.T) {
	it := newRoutineIT(t)
	it.sideEffect(3_000)
	it.stop()
	it.startSidecar()
	it.ends("done")
	it.ranOnce()
}

func TestRealAgentRefusesAllowEverythingDuringARoutinesRun(t *testing.T) {
	it := newRoutineIT(t)
	clitest.WriteScenario(t, it.claudeConfig(), clitest.Scenario{Tool: &clitest.ToolUse{Name: "Bash", Input: map[string]any{"command": "touch proof.txt"}}})
	chat := it.startRun()
	q := it.question(chat)
	rec := it.owner.do(http.MethodPatch, fmt.Sprintf("/api/workspaces/%d/conversations/%d", it.ws, chat.id), map[string]any{"cli_permissions": "allow_all"})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "routine_asks_only") {
		t.Fatalf("allow everything = %d %s", rec.Code, rec.Body)
	}
	if still := it.question(chat); still.ID != q.ID {
		t.Fatalf("the question changed: %+v", still)
	}
	if err := it.svc.Answer(t.Context(), it.owner.id, chat.id, q.ID, false); err != nil {
		t.Fatal(err)
	}
	it.ends("done")
}

func TestRealAgentStopsARoutineWhenThePolicyChangesBetweenAttempts(t *testing.T) {
	it := newRoutineIT(t)
	chat := it.sideEffect(60_000)
	it.stop()
	yes := true
	it.savePolicy(func(u *agentpolicy.Update) { u.DenyPersonalCLILogins = &yes })
	it.startSidecar()
	it.ends("failed agent_policy_model_denied")
	var turn string
	if err := it.db.QueryRow(`SELECT turn FROM unattended_turns WHERE kind = 'routine' AND item = CAST(? AS TEXT)`, it.run).Scan(&turn); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the turn was not stopped", func() bool { return it.over(chat, strings.TrimPrefix(turn, it.turnID(chat, ""))) })
	it.ranOnce()
}

func TestRealAgentStopsATimedOutRoutineOnceTheWorkerIsBack(t *testing.T) {
	it := newRoutineIT(t)
	chat := it.sideEffect(120_000)
	it.swap.use(downWorker{LocalWorker(it.worker)})
	it.ahead.Store(int64(31 * time.Minute))
	it.ends("failed routine_timed_out")
	if n := it.worker.Occupancy().Running; n != 1 {
		t.Fatalf("%d turns during the outage", n)
	}
	it.swap.use(LocalWorker(it.worker))
	it.stopsClaimed(chat)
	it.ranOnce()
}

func TestRealAgentEndsARunWhoseRoutineIsEdited(t *testing.T) {
	it := newRoutineIT(t)
	chat := it.sideEffect(120_000)
	title := "Another"
	if _, err := it.routines.Update(t.Context(), it.ws, it.owner.id, it.routine, routines.Patch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	it.ends("failed routine_acceptance_ended")
	it.stopsClaimed(chat)
	it.ranOnce()
}

func (it *routineIT) stopsClaimed(chat assistantChat) {
	it.t.Helper()
	var turn string
	if err := it.db.QueryRow(`SELECT turn FROM unattended_turns WHERE kind = 'routine' AND item = CAST(? AS TEXT)`, it.run).Scan(&turn); err != nil {
		it.t.Fatal(err)
	}
	eventually(it.t, "the turn was not stopped", func() bool {
		return it.svc.FollowUnattended(it.t.Context()) == nil && it.owedStops() == 0
	})
	if !it.over(chat, strings.TrimPrefix(turn, it.turnID(chat, ""))) {
		it.t.Fatal("the turn still runs")
	}
}

func (it *routineIT) waitsForAnswer() (assistantChat, string) {
	it.t.Helper()
	it.routines.SetWaits(waitsOf{it.svc})
	clitest.WriteScenario(it.t, it.claudeConfig(), clitest.Scenario{Tool: &clitest.ToolUse{Name: "Bash", Input: map[string]any{"command": "echo ran >> effects"}, AppendsTo: it.effects()}})
	chat := it.startRun()
	q := it.question(chat)
	eventually(it.t, "the run doesn't say that it waits", func() bool {
		it.due()
		it.ahead.Add(int64(time.Second))
		return it.waitReason() == routines.WaitApproval
	})
	return chat, q.ID
}

func TestRealAgentGoesOnWithAnAnswerInTime(t *testing.T) {
	it := newRoutineIT(t)
	chat, q := it.waitsForAnswer()
	it.ahead.Store(int64(35 * time.Minute))
	it.due()
	if got := it.state(); got != "running" {
		t.Fatalf("while it waits = %q", got)
	}
	it.ahead.Store(0)
	if err := it.svc.Answer(t.Context(), it.owner.id, chat.id, q, true); err != nil {
		t.Fatal(err)
	}
	it.ends("done")
	it.ranOnce()
}

func TestRealAgentEndsAnUnansweredRoutineAnotherModelWentOnWith(t *testing.T) {
	it := newRoutineIT(t)
	it.restartWorkerWith(func(c *cliworker.Config) { c.AskTimeout = 2 * time.Second })
	it.waitsForAnswer()
	it.useAnotherModel()
	eventually(t, "the worker did not end the turn", func() bool { return it.worker.Occupancy().Running == 0 })
	it.settles()
	it.ends("failed routine_approval_expired")
}

func TestRealAgentEndsAnUnansweredRoutine(t *testing.T) {
	for name, restart := range map[string]bool{"in one go": false, "restarted at the deadline": true} {
		t.Run(name, func(t *testing.T) {
			it := newRoutineIT(t)
			it.restartWorkerWith(func(c *cliworker.Config) { c.AskTimeout = 2 * time.Second })
			chat, q := it.waitsForAnswer()
			if restart {
				it.stop()
				eventually(t, "the worker did not end the turn", func() bool { return it.worker.Occupancy().Running == 0 })
				it.startSidecar()
			}
			it.ends("failed routine_approval_expired")
			it.freed()
			if err := it.svc.Answer(t.Context(), it.owner.id, chat.id, q, true); !errors.Is(err, cliworker.ErrNoPermission) {
				t.Fatalf("a late answer = %v", err)
			}
			if runs, effects := it.claudeRuns(), it.effectCount(); runs != 1 || effects != 0 {
				t.Fatalf("the CLI ran %d times with %d effects", runs, effects)
			}
		})
	}
}
