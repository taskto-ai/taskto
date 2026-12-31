//go:build unix

package cliaccounts

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/routines"
	"taskto.ai/taskto/internal/schedule"
)

type routineEnv struct {
	*assistantEnv
	routines *routines.Service
	sch      *schedule.Service
	ahead    atomic.Int64
	routine  int64
	run      int64
	account  string
}

func newRoutineEnv(t *testing.T) *routineEnv {
	t.Helper()
	e := &routineEnv{assistantEnv: newAssistantEnv(t, Container)}
	e.swappable()
	e.owner.connect(cliworker.Claude)
	e.account = e.owner.accountByID("claude").Selection
	clock := func() time.Time { return time.Now().Add(time.Duration(e.ahead.Load())) }
	e.routines = routines.New(e.db).WithClock(clock)
	e.routines.SetPolicy(agentpolicy.New(e.db))
	e.routines.SetLoginCheck(RoutineLogin)
	e.sch = schedule.New(e.db, access.New(e.db, nil), schedule.Options{Clock: clock})
	if err := e.routines.Enable(e.sch); err != nil {
		t.Fatal(err)
	}
	e.svc.SetUnattended(e.routines.Turns())
	e.svc.clock = clock
	e.svc.holdEvery = 20 * time.Millisecond
	e.useRuntime(keyedRuntime{e.rt})
	e.serve()
	every, find := findSentEvery, findSentFor
	findSentEvery, findSentFor = 10*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { e.worker.Close(); e.svc.wg.Wait(); findSentEvery, findSentFor = every, find })
	return e
}

type keyedRuntime struct{ *scriptedRuntime }

func (k keyedRuntime) CreateConversationKeyed(ctx context.Context, m agentrt.ModelRef, _ string) (int64, error) {
	return k.CreateConversationOn(ctx, m)
}

func (k keyedRuntime) SubmissionStatus(context.Context, int64) (agentrt.SubmissionStatus, error) {
	return agentrt.SubmissionStatus{Status: "queued"}, nil
}

func (k keyedRuntime) Wait(context.Context, int64) (agentrt.Settled, error) {
	return agentrt.Settled{}, context.DeadlineExceeded
}

func (k keyedRuntime) Abort(context.Context, int64) error { return nil }

func (e *routineEnv) serve() {
	e.convs.SetCapabilities(e.agent.Capability)
	e.convs.SetAccountSelector(e.svc)
	e.routines.SetConversations(e.convs)
}

func (e *routineEnv) exec(q string, args ...any) {
	e.t.Helper()
	if _, err := e.db.Exec(q, args...); err != nil {
		e.t.Fatal(err)
	}
}

func (e *routineEnv) due() { e.sch.RunDue(context.Background()) }

func (e *routineEnv) accept() {
	e.t.Helper()
	var login int64
	if err := e.db.QueryRow(`SELECT wait_login FROM cli_accounts WHERE user_id = ? AND cli = 'claude' AND slot = 1`, e.owner.id).Scan(&login); err != nil {
		e.t.Fatal(err)
	}
	e.exec(`UPDATE routines SET accepted_at = '2026-01-01T00:00:00.000Z', accepted_by = owner_id, accepted_login = ? WHERE id = ?`, login, e.routine)
}

func (e *routineEnv) startRun() assistantChat {
	e.t.Helper()
	r, err := e.routines.Create(e.t.Context(), e.ws, e.owner.id, routines.Input{Title: "Morning", Prompt: "fix it", Notify: routines.NotifyOnError,
		Calendar: schedule.Calendar{Days: []string{"mon"}, At: "08:00", Zone: "UTC"}, Model: routines.Model{Provider: "cli-claude", ModelID: "default", Account: e.account}})
	if err != nil {
		e.t.Fatal(err)
	}
	e.routine = r.ID
	e.accept()
	run, err := e.routines.RunNow(e.t.Context(), e.ws, e.owner.id, r.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	e.run = run.ID
	e.due()
	return e.chat()
}

func (e *routineEnv) chat() assistantChat {
	e.t.Helper()
	var id, agent int64
	if err := e.db.QueryRow(`SELECT id, agent_id FROM conversations WHERE origin = 'routine-run:' || ?`, e.run).Scan(&id, &agent); err != nil {
		e.t.Fatalf("no conversation, the run is %s: %v", e.state(), err)
	}
	return assistantChat{id: id, capability: e.agent.Capability(id, agent)}
}

func (e *routineEnv) state() string {
	e.t.Helper()
	var state, code string
	if err := e.db.QueryRow(`SELECT state, error_code FROM routine_runs WHERE id = ?`, e.run).Scan(&state, &code); err != nil {
		e.t.Fatal(err)
	}
	return strings.TrimSuffix(state+" "+code, " ")
}

func (e *routineEnv) turnBody(turn string) turnBody {
	return turnBody{Turn: turn, CLI: "claude", Model: "default", Prompt: "fix it", Account: e.account}
}

func (e *routineEnv) attempt(chat assistantChat, body turnBody) cliworker.Event {
	e.t.Helper()
	code, events, raw := e.call(e.t.Context(), chat.capability, "/cli/turn", body)
	if code != http.StatusOK || len(events) == 0 {
		e.t.Fatalf("turn = %d %s", code, raw)
	}
	return done(events)
}

func (e *routineEnv) restartWorker() { e.restartWorkerWith(nil) }

func (e *routineEnv) restartWorkerWith(tune func(*cliworker.Config)) {
	e.t.Helper()
	cfg := cliworker.Config{Layout: e.layout, Bins: map[cliworker.CLI]string{}, Path: "/usr/bin:/bin", StopGrace: time.Second, UnsafePrivileged: os.Geteuid() == 0}
	for name, path := range clitest.Install(e.t, e.t.TempDir()) {
		cfg.Bins[cliworker.CLI(name)] = path
	}
	if tune != nil {
		tune(&cfg)
	}
	e.worker.Close()
	w, err := cliworker.New(cfg)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(w.Close)
	e.worker = w
	e.swap.use(LocalWorker(w))
}

func (e *routineEnv) savePolicy(change func(*agentpolicy.Update)) {
	e.t.Helper()
	none, off, may := []string{}, false, agentpolicy.AllowAllOwnerMay
	models, spaces, version := []string{}, []agentpolicy.SpaceRef{}, int64(0)
	u := agentpolicy.Update{Version: &version, DeniedClasses: &none, ApprovalClasses: &none, AllowedModels: &models,
		DenyPersonalProviders: &off, DenyPersonalCLILogins: &off, AllowAll: &may, DeniedSpaces: &spaces}
	change(&u)
	if _, _, err := agentpolicy.New(e.db).Save(e.t.Context(), e.ws, e.owner.id, u); err != nil {
		e.t.Fatal(err)
	}
}

func (e *routineEnv) running(chat assistantChat, body turnBody) (drop func()) {
	e.t.Helper()
	ctx, cancel := context.WithCancel(e.t.Context())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_, _, _ = e.call(ctx, chat.capability, "/cli/turn", body)
	}()
	eventually(e.t, "the CLI did not start", func() bool { return e.claudeRuns() == 1 })
	return func() { cancel(); <-ended }
}

func (e *routineEnv) turnID(chat assistantChat, turn string) string {
	return fmt.Sprintf("c%d-%s", chat.id, turn)
}

func (e *routineEnv) over(chat assistantChat, turn string) bool {
	t, ok, err := e.svc.worker.FindTurn(e.owner.id, e.turnID(chat, turn))
	return err == nil && (!ok || t.Over())
}

func TestARoutinesTurnAlwaysAsksWhateverTheChatAndTheOwnersDefaultSay(t *testing.T) {
	e := newRoutineEnv(t)
	e.exec(`INSERT INTO chat_preferences (workspace_id, user_id, cli_permissions) VALUES (?, ?, 'allow_all')`, e.ws, e.owner.id)
	chat := e.startRun()
	e.exec(`UPDATE conversations SET cli_permissions = 'allow_all' WHERE id = ?`, chat.id)
	if d := e.attempt(chat, e.turnBody("a")); d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
	turn, ok, err := e.svc.worker.FindTurn(e.owner.id, e.turnID(chat, "a"))
	if err != nil || !ok || turn.Spec().Permissions != cliworker.Ask {
		t.Fatalf("the turn ran with %+v, %v", turn, err)
	}
	if args := turnCalls(t, e.claudeConfig())[0].Args; slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, "dangerously") }) {
		t.Fatalf("args = %v", args)
	}
}

func TestNobodyAllowsEverythingWhileARoutinesRunIsOpen(t *testing.T) {
	e := newRoutineEnv(t)
	chat := e.startRun()
	path := fmt.Sprintf("/api/workspaces/%d/conversations/%d", e.ws, chat.id)
	rec := e.owner.do(http.MethodPatch, path, map[string]any{"cli_permissions": "allow_all"})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "routine_asks_only") {
		t.Fatalf("allow everything = %d %s", rec.Code, rec.Body)
	}
	var now string
	if err := e.db.QueryRow(`SELECT cli_permissions FROM conversations WHERE id = ?`, chat.id).Scan(&now); err != nil || now != "ask" {
		t.Fatalf("permissions = %q, %v", now, err)
	}
	e.exec(`UPDATE routine_runs SET state = 'done' WHERE id = ?`, e.run)
	expect(t, e.owner.do(http.MethodPatch, path, map[string]any{"cli_permissions": "allow_all"}), http.StatusOK)
}

func TestARoutinesTurnIsRefusedBeforeItStarts(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*routineEnv)
		body   func(*turnBody)
	}{
		"no acceptance": {change: func(e *routineEnv) {
			e.exec(`UPDATE routines SET accepted_at = NULL, accepted_by = NULL, accepted_login = NULL WHERE id = ?`, e.routine)
		}},
		"run over":  {change: func(e *routineEnv) { e.exec(`UPDATE routine_runs SET state = 'failed' WHERE id = ?`, e.run) }},
		"run gone":  {change: func(e *routineEnv) { e.exec(`DELETE FROM routines WHERE id = ?`, e.routine) }},
		"new login": {change: func(e *routineEnv) { e.exec(`UPDATE cli_accounts SET wait_login = wait_login + 1`) }},
		"policy on classes": {change: func(e *routineEnv) {
			e.savePolicy(func(u *agentpolicy.Update) { u.DeniedClasses = &[]string{"external"} })
		}},
		"policy on logins": {change: func(e *routineEnv) {
			yes := true
			e.savePolicy(func(u *agentpolicy.Update) { u.DenyPersonalCLILogins = &yes })
		}},
		"not the container worker": {change: func(e *routineEnv) { e.svc.mode = Local }},
		"no account":               {body: func(b *turnBody) { b.Account = "" }},
		"another account":          {body: func(b *turnBody) { b.Account = "claude-2.1" }},
		"another model":            {body: func(b *turnBody) { b.Model = "opus" }},
		"Codex":                    {body: func(b *turnBody) { b.CLI = "codex" }},
		"Grok Build":               {body: func(b *turnBody) { b.CLI = "grok" }},
		"OpenCode":                 {body: func(b *turnBody) { b.CLI = "opencode" }},
		"Antigravity":              {body: func(b *turnBody) { b.CLI = "antigravity" }},
		"a resumed limit wait":     {body: func(b *turnBody) { b.ResumeAttempt = "x" }},
	} {
		t.Run(name, func(t *testing.T) {
			e := newRoutineEnv(t)
			chat := e.startRun()
			body := e.turnBody("a")
			if tc.change != nil {
				tc.change(e)
			}
			if tc.body != nil {
				tc.body(&body)
			}
			if d := e.attempt(chat, body); d.Status != cliworker.StatusFailed || d.EffectsUnknown || d.Limited {
				t.Fatalf("done = %+v", d)
			}
			if n := e.claudeRuns(); n != 0 {
				t.Fatalf("the CLI ran %d times", n)
			}
		})
	}
}

func TestARoutinesTurnLostByTheWorkerIsNeverSentAgain(t *testing.T) {
	for _, replay := range []bool{true, false} {
		t.Run(fmt.Sprint(replay), func(t *testing.T) {
			e := newRoutineEnv(t)
			chat := e.startRun()
			clitest.WriteScenario(t, e.claudeConfig(), clitest.Scenario{SleepMS: 60_000})
			e.running(chat, e.turnBody("a"))()
			e.restartWorker()
			clitest.WriteScenario(t, e.claudeConfig(), clitest.Scenario{})
			body := e.turnBody("a")
			body.Replay = replay
			if d := e.attempt(chat, body); !d.EffectsUnknown || d.Status != cliworker.StatusFailed {
				t.Fatalf("done = %+v", d)
			}
			if d := e.attempt(chat, e.turnBody("b")); !d.EffectsUnknown {
				t.Fatalf("another turn after the lost one = %+v", d)
			}
			if n := e.claudeRuns(); n != 1 {
				t.Fatalf("the CLI ran %d times", n)
			}
		})
	}
}

func TestARoutinesTurnTheWorkerStillKnowsGoesOn(t *testing.T) {
	e := newRoutineEnv(t)
	chat := e.startRun()
	clitest.WriteScenario(t, e.claudeConfig(), clitest.Scenario{SleepMS: 1500})
	e.running(chat, e.turnBody("a"))()
	body := e.turnBody("a")
	body.Replay = true
	if d := e.attempt(chat, body); d.Status != cliworker.StatusOK || d.EffectsUnknown {
		t.Fatalf("done = %+v", d)
	}
	if n := e.claudeRuns(); n != 1 {
		t.Fatalf("the CLI ran %d times", n)
	}
}

func TestAnUnreachableWorkerLeavesASentRoutineTurnUnknown(t *testing.T) {
	e := newRoutineEnv(t)
	chat := e.startRun()
	clitest.WriteScenario(t, e.claudeConfig(), clitest.Scenario{SleepMS: 60_000})
	e.running(chat, e.turnBody("a"))()
	e.swap.use(downWorker{LocalWorker(e.worker)})
	if d := e.attempt(chat, e.turnBody("a")); !d.EffectsUnknown {
		t.Fatalf("done = %+v", d)
	}
	e.ahead.Store(int64(routines.RunLimit + time.Minute))
	e.due()
	e.swap.use(LocalWorker(e.worker))
	e.stoppedForGood(chat)
}

type downWorker struct{ Worker }

func (downWorker) FindTurn(cliowner.Account, string) (Turn, error) {
	return nil, cliworker.ErrUnreachable
}

func (downWorker) StopTurn(cliowner.Account, string) error { return cliworker.ErrUnreachable }

func (downWorker) EndTurn(context.Context, cliowner.Account, string) (cliworker.TurnEnd, error) {
	return cliworker.TurnEnd{}, cliworker.ErrUnreachable
}

type lostAnswer struct{ Worker }

func (l lostAnswer) StartTurn(spec cliworker.TurnSpec) (Turn, bool, error) {
	if _, _, err := l.Worker.StartTurn(spec); err != nil {
		return nil, false, err
	}
	return nil, false, cliworker.ErrUnreachable
}

func TestAStartWhoseAnswerWasLostIsNeverLetGo(t *testing.T) {
	e := newRoutineEnv(t)
	chat := e.startRun()
	clitest.WriteScenario(t, e.claudeConfig(), clitest.Scenario{SleepMS: 60_000})
	e.swap.use(lostAnswer{LocalWorker(e.worker)})
	if d := e.attempt(chat, e.turnBody("a")); d.Status != cliworker.StatusFailed || d.EffectsUnknown {
		t.Fatalf("done = %+v", d)
	}
	e.ahead.Store(int64(routines.RunLimit + time.Minute))
	e.due()
	e.swap.use(LocalWorker(e.worker))
	e.stoppedForGood(chat)
	if n := e.claudeRuns(); n != 0 {
		t.Fatalf("the CLI ran %d times", n)
	}
}

func TestAChangeBetweenTwoAttemptsStopsARoutinesTurn(t *testing.T) {
	e := newRoutineEnv(t)
	chat := e.startRun()
	clitest.WriteScenario(t, e.claudeConfig(), clitest.Scenario{SleepMS: 60_000})
	e.running(chat, e.turnBody("a"))()
	yes := true
	e.savePolicy(func(u *agentpolicy.Update) { u.DenyPersonalCLILogins = &yes })
	again := make(chan cliworker.Event, 1)
	go func() { again <- e.attempt(chat, e.turnBody("a")) }()
	e.stoppedForGood(chat)
	if d := <-again; d.Status == cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
	if n := e.claudeRuns(); n != 1 {
		t.Fatalf("the CLI ran %d times", n)
	}
}

func TestARoutineAtItsUsageLimitNeitherWaitsNorSwitches(t *testing.T) {
	e := newRoutineEnv(t)
	e.owner.connectAccount("claude-2")
	e.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"account": "claude"}, {"account": "claude-2"}}})
	e.exec(`UPDATE cli_switching SET wait_for_limit = 1 WHERE user_id = ?`, e.owner.id)
	if err := e.convs.EnableSettling(e.sch); err != nil {
		t.Fatal(err)
	}
	e.svc.SetLimitWaits(e.convs)
	chat := e.startRun()
	clitest.WriteScenario(t, e.claudeConfig(), clitest.Scenario{RejectedWindow: "five_hour", Fail: "You've hit your usage limit"})
	if d := e.attempt(chat, e.turnBody("a")); d.Status != cliworker.StatusFailed || !d.Limited || d.Continue {
		t.Fatalf("done = %+v", d)
	}
	if d := e.attempt(chat, e.turnBody("b")); d.Status != cliworker.StatusFailed || d.Continue {
		t.Fatalf("another turn after the limit = %+v", d)
	}
	var waits int
	if err := e.db.QueryRow(`SELECT count(*) FROM scheduled_jobs WHERE kind LIKE '%limit%'`).Scan(&waits); err != nil || waits != 0 {
		t.Fatalf("%d waits, %v", waits, err)
	}
	if first, second := e.runsOf(""), e.runsOf("2"); first != 1 || second != 0 {
		t.Fatalf("the accepted account ran %d turns and the other %d", first, second)
	}
}

func TestTheOwnersOwnMessageInARoutinesChatIsAnOrdinaryTurn(t *testing.T) {
	e := newRoutineEnv(t)
	chat := e.startRun()
	e.exec(`UPDATE routine_runs SET state = 'done' WHERE id = ?`, e.run)
	var first int64
	if err := e.db.QueryRow(`SELECT origin_submission FROM conversations WHERE id = ?`, chat.id).Scan(&first); err != nil {
		t.Fatal(err)
	}
	for name, inputs := range map[string][]int64{"none given": nil, "the run's": {first}, "both": {first + 50, first}} {
		body := e.turnBody("r")
		body.Inputs = inputs
		if d := e.attempt(chat, body); d.Status == cliworker.StatusOK || e.claudeRuns() != 0 {
			t.Fatalf("%s: done = %+v", name, d)
		}
	}
	body := e.turnBody("mine")
	body.Inputs = []int64{first + 50}
	if d := e.attempt(chat, body); d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
}

func TestARoutinesToolsEndWithWhatItsOwnerAccepted(t *testing.T) {
	e := newRoutineEnv(t)
	chat := e.startRun()
	clitest.WriteScenario(t, e.claudeConfig(), clitest.Scenario{SleepMS: 60_000})
	drop := e.running(chat, e.turnBody("a"))
	defer func() {
		e.worker.Stop(e.turnID(chat, "a"))
		drop()
	}()
	token := ""
	for _, v := range turnCalls(t, e.claudeConfig())[0].Env {
		if rest, ok := strings.CutPrefix(v, "TASKTO_TOOLS_TOKEN="); ok {
			token = rest
		}
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, ToolsPath, nil)
	r.Header.Set("Authorization", "Bearer "+token)
	caller, err := e.svc.ToolsCaller(r)
	if err != nil || !caller.Unattended || !caller.CLITurn || caller.Conversation != chat.id {
		t.Fatalf("caller = %+v, %v", caller, err)
	}
	e.exec(`UPDATE routines SET accepted_at = NULL, accepted_by = NULL, accepted_login = NULL WHERE id = ?`, e.routine)
	if _, err := e.svc.ToolsCaller(r); !errors.Is(err, errToolsWithdrawn) {
		t.Fatalf("after the acceptance ended = %v", err)
	}
}

func TestARoutineWaitsForAFullWorkerAndRunsOnce(t *testing.T) {
	e := newRoutineEnv(t)
	chat := e.startRun()
	clitest.WriteScenario(t, e.claudeConfig(), clitest.Scenario{SleepMS: 60_000})
	limit := e.worker.Occupancy().MaxPerUser
	for i := range limit {
		if _, _, err := e.worker.Start(cliworker.TurnSpec{ID: fmt.Sprintf("other-%d", i), User: e.owner.id, Identity: e.acct(e.owner.id).Identity,
			CLI: cliworker.Claude, Conversation: chat.id + 100 + int64(i), Prompt: "another chat", Session: fmt.Sprintf("00000000-0000-4000-8000-%012d", i+1)}); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "the other turns did not fill the worker", func() bool { return e.claudeRuns() == limit })
	clitest.WriteScenario(t, e.claudeConfig(), clitest.Scenario{})
	ctx, cancel := context.WithCancel(t.Context())
	dropped := make(chan struct{})
	go func() {
		defer close(dropped)
		_, _, _ = e.call(ctx, chat.capability, "/cli/turn", e.turnBody("a"))
	}()
	eventually(t, "the routine's turn did not queue", func() bool { return e.worker.Occupancy().Waiting == 1 })
	cancel()
	<-dropped
	ended := make(chan cliworker.Event, 1)
	go func() {
		body := e.turnBody("a")
		body.Replay = true
		_, events, _ := e.call(t.Context(), chat.capability, "/cli/turn", body)
		if len(events) == 0 {
			events = []cliworker.Event{{}}
		}
		ended <- events[len(events)-1]
	}()
	select {
	case d := <-ended:
		t.Fatalf("the turn ended while the worker was full: %+v", d)
	case <-time.After(300 * time.Millisecond):
	}
	if n, state := e.claudeRuns(), e.state(); n != limit || state != "running" {
		t.Fatalf("%d runs on a full worker, the run is %s", n, state)
	}
	e.worker.Stop("other-0")
	select {
	case d := <-ended:
		if d.Status != cliworker.StatusOK || d.EffectsUnknown {
			t.Fatalf("done = %+v", d)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the turn did not run once a slot was free")
	}
	if n := e.claudeRuns(); n != limit+1 {
		t.Fatalf("the CLI ran %d times, want %d", n, limit+1)
	}
}
