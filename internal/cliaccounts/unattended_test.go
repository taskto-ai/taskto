//go:build unix

package cliaccounts

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/instancelimits"
	"taskto.ai/taskto/internal/unattended"
	"taskto.ai/taskto/internal/usageprices"
)

func (x *errandEnv) runsOK(turn string, errand int64) {
	x.t.Helper()
	if d := done(x.turn(x.conv, x.body(turn, errand))); d.Status != cliworker.StatusOK {
		x.t.Fatalf("turn %s = %+v", turn, d)
	}
}

func TestAnUnattendedTurnRunsAndTellsItsFeatureOnceHowItEnded(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.runsOK("t1", 1)
	eventually(t, "the end was never recorded", func() bool { s, _ := x.state("t1"); return s == "ended" })
	if err := x.follow(); err != nil {
		t.Fatal(err)
	}
	if end, times := x.endedAs(); times != 1 || !end.MayHaveRun || end.Turn != x.id("t1") || end.Reason != "" || end.Status != string(cliworker.StatusOK) {
		t.Fatalf("told %d times: %+v", times, end)
	}
	call := turnCalls(t, x.dirs(x.owner.id).Config(cliworker.Claude))[0]
	if call.Prompt == "" {
		t.Fatalf("call = %+v", call)
	}
}

type withdrawalOf struct {
	do     func(x *errandEnv)
	reason string
}

func withdrawals() map[string]withdrawalOf {
	return map[string]withdrawalOf{
		"taken back": {func(x *errandEnv) {
			if err := x.withdraw(); err != nil {
				x.t.Error(err)
			}
		}, "errand_over"},
		"taken back, no stop recorded": {func(x *errandEnv) { x.sql(`UPDATE errands SET allowed = 0`) }, "errand_over"},
		"workspace suspended": {func(x *errandEnv) {
			x.sql(`INSERT INTO workspace_deletions (workspace_id, workspace_created_at, requested_at, purge_after)
				SELECT id, created_at, '2026-01-01T00:00:00.000Z', '2026-02-01T00:00:00.000Z' FROM workspaces WHERE id = ?`, x.ws)
		}, unattended.ReasonNotAllowed},
		"owner disabled": {func(x *errandEnv) {
			x.sql(`UPDATE users SET disabled_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, x.owner.id)
		}, unattended.ReasonNotAllowed},
		"signed in again": {func(x *errandEnv) { x.sql(`UPDATE cli_accounts SET wait_login = wait_login + 1`) }, unattended.ReasonLoginRequired},
		"policy": {func(x *errandEnv) {
			policytest.PutApprovals(x.t, agentpolicy.New(x.db), x.ws, x.owner.id, []string{"external"}, nil, "owner_may")
		}, string(agentpolicy.ReasonToolClass)},
	}
}

func (x *errandEnv) neverRan(turn string, before int, d cliworker.Event, reason string) {
	x.t.Helper()
	if d.Status == cliworker.StatusOK || x.runs() != before {
		x.t.Fatalf("the CLI ran: %+v", d)
	}
	eventually(x.t, "the turn stayed open", func() bool {
		_ = x.follow()
		s, _ := x.state(turn)
		return s == "ended"
	})
	if end, times := x.endedAs(); times != 1 || end.MayHaveRun || end.Reason != reason {
		x.t.Fatalf("told %d times: %+v, want the reason %s", times, end, reason)
	}
}

func (x *errandEnv) busyWorker() (turn string) {
	x.t.Helper()
	_, _, err := x.worker.Start(cliworker.TurnSpec{ID: "ahead", User: x.owner.id, Identity: x.acct(x.owner.id).Identity, CLI: cliworker.Claude, Conversation: 1,
		Session: "00000000-0000-4000-8000-000000000001", Prompt: "work", Permissions: cliworker.Ask})
	if err != nil {
		x.t.Fatal(err)
	}
	return "ahead"
}

func TestAWithdrawalBeforeTheCLIStartsAlwaysWins(t *testing.T) {
	for name, end := range withdrawals() {
		t.Run(name+" between the claim and its start", func(t *testing.T) {
			x := newErrandEnv(t, nil)
			x.svc.beforeServerStart = func() { end.do(x) }
			x.neverRan("t1", 0, done(x.turn(x.conv, x.body("t1", 1))), end.reason)
		})
		t.Run(name+" between the claim and the worker", func(t *testing.T) {
			x := newErrandEnv(t, nil)
			put(x.relay, &x.relay.onStart, func() { end.do(x) })
			x.neverRan("t1", 0, done(x.turn(x.conv, x.body("t1", 1))), end.reason)
		})
		t.Run(name+" in the worker's queue", func(t *testing.T) {
			x := newErrandEnv(t, func(c *cliworker.Config) { c.MaxTurns, c.MaxTurnsPerUser = 1, 1 })
			x.scenario(clitest.Scenario{SleepMS: 20000})
			ahead := x.busyWorker()
			eventually(t, "the turn ahead never ran", func() bool { return x.runs() == 1 })
			ended := x.inBackground(t.Context(), x.body("t1", 1))
			eventually(t, "the turn never reached the queue", func() bool { _, ok := x.worker.Turn(x.id("t1")); return ok })
			end.do(x)
			x.worker.Stop(ahead)
			x.neverRan("t1", 1, x.ends(ended), end.reason)
		})
	}
}

func TestAWithdrawalWhileTheTurnWaitsForAnInstanceSlotWins(t *testing.T) {
	every := slotEvery
	slotEvery = 20 * time.Millisecond
	t.Cleanup(func() { slotEvery = every })
	x := newErrandEnv(t, nil)
	slots := x.slots(1)
	release, err := slots.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	ended := x.inBackground(t.Context(), x.body("t1", 1))
	eventually(t, "the turn was never claimed", func() bool { s, _ := x.state("t1"); return s == "claimed" })
	admitting := x.svc.admitting.has(x.id("t1"))
	if !admitting || slots.Held() != 1 {
		t.Fatalf("the turn did not wait: %v, %d slots", admitting, slots.Held())
	}
	if err := x.withdraw(); err != nil {
		t.Fatal(err)
	}
	x.neverRan("t1", 0, x.ends(ended), "errand_over")
	release()
	if n := slots.Held(); n != 0 {
		t.Fatalf("%d slots held", n)
	}
}

func (x *errandEnv) slots(limit int) *instancelimits.Counter {
	c := instancelimits.NewCounter(instancelimits.Turns)
	c.SetLimit(limit)
	x.svc.SetBudgets(budgets.LimitTurns(budgets.New(x.db, usageprices.New(x.db)), c))
	return c
}

func (x *errandEnv) confirmed() {
	if err := x.follow(); err != nil {
		x.t.Error(err)
	}
	if s, _ := x.state("t1"); s != "ended" {
		x.t.Errorf("the stop was not confirmed: %s", s)
	}
}

func TestAWithdrawalDuringTheStartIsSavedAtOnceAndEndsTheTurn(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.scenario(clitest.Scenario{SleepMS: 20000})
	put(x.relay, &x.relay.onBegin, func() {
		if err := x.withdraw(); err != nil {
			t.Error(err)
		}
	})
	ended := x.inBackground(t.Context(), x.body("t1", 1))
	eventually(t, "the start was never delivered", func() bool { return len(x.relay.begins()) == 1 })
	if err := x.follow(); err != nil {
		t.Fatal(err)
	}
	if d := x.ends(ended); d.Status != cliworker.StatusStopped {
		t.Fatalf("done = %+v", d)
	}
	eventually(t, "the end was never recorded", func() bool { _ = x.follow(); s, _ := x.state("t1"); return s == "ended" })
	if end, times := x.endedAs(); times != 1 || !end.MayHaveRun || end.Reason != "errand_over" {
		t.Fatalf("told %d times: %+v", times, end)
	}
}

func TestNothingStartsOnceAStopIsConfirmed(t *testing.T) {
	x := newErrandEnv(t, nil)
	put(x.relay, &x.relay.onBegin, func() {
		if err := x.withdraw(); err != nil {
			t.Error(err)
		}
		x.confirmed()
	})
	x.neverRan("t1", 0, done(x.turn(x.conv, x.body("t1", 1))), "errand_over")
	eventually(t, "the start was never delivered", func() bool { return len(x.relay.begins()) == 1 })
}

func TestNothingIsAllowedOnceAStopIsConfirmed(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.scenario(clitest.Scenario{Tool: touchFile})
	ended := x.inBackground(t.Context(), x.body("t1", 1))
	q := x.question()
	put(x.relay, &x.relay.onAllow, func() {
		if err := x.withdraw(); err != nil {
			t.Error(err)
		}
		x.confirmed()
	})
	if err := x.allow(q.ID); !errors.Is(err, cliworker.ErrNoPermission) {
		t.Fatalf("answer = %v", err)
	}
	if d := x.ends(ended); d.Status != cliworker.StatusStopped {
		t.Fatalf("done = %+v", d)
	}
}

var touchFile = &clitest.ToolUse{Name: "Bash", Input: map[string]any{"command": "touch proof.txt"}}

func (x *errandEnv) allow(id string) error {
	return x.svc.Answer(context.Background(), x.owner.id, x.conv, id, true)
}

func TestAnAnswerIsRefusedOnceTheWorkIsNoLongerAllowed(t *testing.T) {
	for name, end := range withdrawals() {
		t.Run(name, func(t *testing.T) {
			x := newErrandEnv(t, nil)
			x.scenario(clitest.Scenario{Tool: touchFile})
			ended := x.inBackground(t.Context(), x.body("t1", 1))
			q := x.question()
			end.do(x)
			if err := x.allow(q.ID); !errors.Is(err, cliworker.ErrNoPermission) {
				t.Fatalf("answer = %v", err)
			}
			if d := x.ends(ended); d.Status != cliworker.StatusStopped {
				t.Fatalf("done = %+v", d)
			}
			if !x.stopped(x.id("t1")) {
				t.Fatal("the worker was never told to stop")
			}
		})
	}
}

func TestAChangeDuringAnAnswerIsSavedAtOnceAndEndsTheTurn(t *testing.T) {
	for _, name := range []string{"taken back", "policy", "signed in again"} {
		t.Run(name, func(t *testing.T) {
			x := newErrandEnv(t, nil)
			x.scenario(clitest.Scenario{Tool: touchFile, SleepMS: 1000})
			ended := x.inBackground(t.Context(), x.body("t1", 1))
			q := x.question()
			put(x.relay, &x.relay.onAllow, func() { withdrawals()[name].do(x) })
			if err := x.allow(q.ID); err != nil {
				t.Fatalf("answer = %v", err)
			}
			if err := x.allow(q.ID); !errors.Is(err, cliworker.ErrNoPermission) {
				t.Fatalf("a second answer = %v", err)
			}
			if err := x.follow(); err != nil {
				t.Fatal(err)
			}
			x.ends(ended)
			eventually(t, "the turn stayed open", func() bool { _ = x.follow(); s, _ := x.state("t1"); return s == "ended" })
			if end, _ := x.endedAs(); end.Reason != withdrawals()[name].reason {
				t.Fatalf("end = %+v", end)
			}
		})
	}
}

func TestAnAnswerIsForTheTurnThatAskedAndADenialAlwaysGoesThrough(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.scenario(clitest.Scenario{Tool: touchFile})
	ended := x.inBackground(t.Context(), x.body("t1", 1))
	q := x.question()
	other := x.conversation(x.owner)
	if err := x.svc.Answer(t.Context(), x.owner.id, other, q.ID, true); !errors.Is(err, cliworker.ErrNoPermission) {
		t.Fatalf("an answer from another conversation = %v", err)
	}
	if err := x.withdraw(); err != nil {
		t.Fatal(err)
	}
	if err := x.svc.Answer(t.Context(), x.owner.id, x.conv, q.ID, false); err != nil {
		t.Fatalf("a denial = %v", err)
	}
	x.ends(ended)
}

func TestAnOrdinaryChatIsAnsweredAsBefore(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.scenario(clitest.Scenario{Tool: touchFile})
	ended := x.inBackground(t.Context(), turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "run it", Inputs: []int64{99}})
	q := x.question()
	if err := x.withdraw(); err != nil {
		t.Fatal(err)
	}
	if err := x.allow(q.ID); err != nil {
		t.Fatalf("answer = %v", err)
	}
	if d := x.ends(ended); d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
	if s, _ := x.state("t1"); s != "" {
		t.Fatalf("an ordinary turn has a record: %s", s)
	}
}

func (x *errandEnv) runningErrand() chan cliworker.Event {
	x.t.Helper()
	x.scenario(clitest.Scenario{SleepMS: 20000})
	ended := x.inBackground(x.t.Context(), x.body("t1", 1))
	eventually(x.t, "the CLI never started", func() bool { return x.runs() == 1 })
	return ended
}

func TestAStopIsOwedUntilTheWorkerConfirmsTheTurnEnded(t *testing.T) {
	for name, outage := range map[string]struct{ off, on func(x *errandEnv) }{
		"worker unreachable": {func(x *errandEnv) { x.relay.unreachable(true) }, func(x *errandEnv) { x.relay.unreachable(false) }},
		"coding agents off":  {func(x *errandEnv) { x.svc.mode = Off }, func(x *errandEnv) { x.svc.mode = Container }},
	} {
		t.Run(name, func(t *testing.T) {
			x := newErrandEnv(t, nil)
			x.runningErrand()
			outage.off(x)
			if err := x.withdraw(); err != nil {
				t.Fatal(err)
			}
			for range 3 {
				_ = x.follow()
			}
			if s, reason := x.state("t1"); s != "started" || reason != "errand_over" {
				t.Fatalf("the stop is %s, %q", s, reason)
			}
			if over, err := x.svc.UnattendedTurnOver(t.Context(), unattended.Work{Kind: "errand", Item: "1"}); err != nil || over {
				t.Fatalf("over = %v, %v", over, err)
			}
			if _, err := x.db.Exec(`DELETE FROM unattended_turns`); err == nil {
				t.Fatal("an owed stop could be deleted")
			}
			x.svc.mu.Lock()
			x.svc.stops = map[string]time.Time{}
			x.svc.mu.Unlock()
			outage.on(x)
			eventually(t, "the owed stop never reached the worker", func() bool {
				_ = x.follow()
				s, _ := x.state("t1")
				return s == "ended"
			})
			if turn, ok := x.worker.Turn(x.id("t1")); ok && !turn.Over() {
				t.Fatal("the turn is recorded as ended while it runs")
			}
			if end, times := x.endedAs(); times != 1 || !end.MayHaveRun || end.Reason != "errand_over" {
				t.Fatalf("told %d times: %+v", times, end)
			}
		})
	}
}

func TestTheOwnersStopIsStoredEvenWhenTheWorkerCantBeReached(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.runningErrand()
	x.relay.unreachable(true)
	if code, _, _ := x.post(x.conv, "/cli/stop", map[string]any{"turn": "t1"}); code == http.StatusNoContent {
		t.Fatal("the stop was reported as done")
	}
	if s, reason := x.state("t1"); s != "started" || reason != unattended.ReasonStopped {
		t.Fatalf("the stop is %s, %q", s, reason)
	}
	x.relay.unreachable(false)
}

func TestStuckStopsDontKeepALaterOneWaiting(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.runningErrand()
	for n := range stopsBatch + 20 {
		x.sql(`INSERT INTO unattended_turns (kind, item, turn, user_id, workspace_id, conversation_id, cli, model, account, login, state, stop_reason, created_at)
			VALUES ('errand', ?, ?, ?, ?, 1, 'claude', 'default', 'claude', 0, 'started', 'errand_over', 0)`, fmt.Sprintf("stuck%d", n), fmt.Sprintf("stuck%d", n), x.owner.id, x.ws)
	}
	x.sql(`UPDATE unattended_turns SET tried_at = 1 WHERE item = '1'`)
	if err := x.withdraw(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := x.follow(); err == nil {
			t.Fatal("the stuck stops were not stuck")
		}
	}
	if !x.stopped(x.id("t1")) {
		t.Fatal("the later stop was never tried")
	}
}

func TestOneWorkItemNeverRunsTwice(t *testing.T) {
	for name, replay := range map[string]bool{"sent again": false, "replayed": true} {
		for _, turn := range []string{"t1", "t2"} {
			t.Run(name+" as "+turn, func(t *testing.T) {
				x := newErrandEnv(t, nil)
				x.runsOK("t1", 1)
				eventually(t, "the end was never recorded", func() bool { s, _ := x.state("t1"); return s == "ended" })
				again := x.body(turn, 1)
				again.Replay = replay
				d := done(x.turn(x.conv, again))
				if turn == "t2" && (d.Status == cliworker.StatusOK || !d.EffectsUnknown) {
					t.Errorf("another turn = %+v", d)
				}
				if n := x.runs(); n != 1 {
					t.Fatalf("one errand ran %d times", n)
				}
				x.errand(2)
				x.runsOK("t3", 2)
			})
		}
	}
}

func TestTheSameWorkUnderTwoTurnsAtOnceRunsOnce(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.scenario(clitest.Scenario{SleepMS: 300})
	var all []chan cliworker.Event
	for _, turn := range []string{"t1", "t2", "t3", "t1"} {
		all = append(all, x.inBackground(t.Context(), x.body(turn, 1)))
	}
	for _, ended := range all {
		x.ends(ended)
	}
	if n := x.runs(); n != 1 {
		t.Fatalf("one errand ran %d times", n)
	}
}

func TestAnUnattendedTurnStartsOnlyInTheContainerAndOnItsOwnAccount(t *testing.T) {
	x := newErrandEnv(t, nil)
	for _, mode := range []Mode{Local, LocalUnsafe, Off} {
		x.svc.mode = mode
		if d := done(x.turn(x.conv, x.body("t1", 1))); d.Status != cliworker.StatusFailed {
			t.Errorf("in %s = %+v", mode, d)
		}
	}
	x.svc.mode = Container
	body := x.body("t1", 1)
	body.Account = ""
	if d := done(x.turn(x.conv, body)); d.Status != cliworker.StatusFailed {
		t.Errorf("with no account = %+v", d)
	}
	if n := x.runs(); n != 0 {
		t.Fatalf("the CLI ran %d times", n)
	}
}

func TestAnUnattendedTurnsToolsEndWithItsWork(t *testing.T) {
	e, _ := newToolsEnvIn(t, Container)
	x := errandsOn(e)
	x.sql(`UPDATE errands SET tools = 1`)
	x.runningErrand()
	p := x.askingAs(x.owner)
	p.Conversation = x.conv
	tools, err := x.svc.toolsFor(t.Context(), x.id("t1"), p)
	if err != nil || tools == nil {
		t.Fatalf("tools = %+v, %v", tools, err)
	}
	list := func() toolReply { return x.callTool(tools.Token, "list_spaces", map[string]any{}) }
	if r := list(); !r.ran() {
		t.Fatalf("a tool of a running errand = %+v", r)
	}
	if err := x.withdraw(); err != nil {
		t.Fatal(err)
	}
	if r := list(); r.ran() {
		t.Fatalf("a tool ran after the errand was over: %+v", r)
	}
}

func TestAnUnattendedTurnHasToolsOnlyWhenItsWorkSaysSo(t *testing.T) {
	e, _ := newToolsEnvIn(t, Container)
	x := errandsOn(e)
	x.runningErrand()
	turn, ok := x.worker.Turn(x.id("t1"))
	if !ok || turn.Spec().Tools != nil {
		t.Fatalf("the turn got tools: %v", ok)
	}
	p := x.askingAs(x.owner)
	p.Conversation = x.conv
	tools, err := x.svc.toolsFor(t.Context(), x.id("t1"), p)
	if err != nil {
		t.Fatal(err)
	}
	if r := x.callTool(tools.Token, "list_spaces", map[string]any{}); r.ran() {
		t.Fatalf("a tool ran for a turn without tools: %+v", r)
	}
}

func TestAStartWhoseRecordIsLostEndsAndIsNeverMadeAgain(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.sql(`CREATE TABLE no_such (id INTEGER PRIMARY KEY)`)
	x.sql(`CREATE TABLE spoils (id INTEGER REFERENCES no_such(id) DEFERRABLE INITIALLY DEFERRED)`)
	x.sql(`CREATE TRIGGER spoil_the_commit AFTER UPDATE ON unattended_turns WHEN NEW.state = 'started' BEGIN INSERT INTO spoils VALUES (1); END`)
	x.scenario(clitest.Scenario{SleepMS: 20000})
	x.ends(x.inBackground(t.Context(), x.body("t1", 1)))
	eventually(t, "the turn stayed open", func() bool { _ = x.follow(); s, _ := x.state("t1"); return s == "ended" })
	if end, times := x.endedAs(); times != 1 || !end.MayHaveRun || end.Reason != unattended.ReasonUnknown {
		t.Fatalf("told %d times: %+v", times, end)
	}
	x.relay.forget(x.id("t1"))
	x.lostForGood("t1", 1)
}

func (x *errandEnv) lostForGood(turn string, sent int) {
	x.t.Helper()
	runs := x.runs()
	if d := done(x.turn(x.conv, x.body(turn, 1))); d.Status != cliworker.StatusFailed || !d.EffectsUnknown {
		x.t.Fatalf("done = %+v", d)
	}
	x.relay.mu.Lock()
	defer x.relay.mu.Unlock()
	if x.relay.starts != sent || x.runs() != runs {
		x.t.Fatalf("the worker was asked %d times and the CLI ran %d times more", x.relay.starts, x.runs()-runs)
	}
}

func TestAStartACrashLeftUndecidedIsNeverMadeAgain(t *testing.T) {
	for name, between := range map[string]func(x *errandEnv){
		"asked again at once":       func(*errandEnv) {},
		"after the server followed": func(x *errandEnv) { _ = x.follow() },
	} {
		t.Run(name, func(t *testing.T) {
			x := newErrandEnv(t, nil)
			x.claimed("t1")
			if ok, err := unattended.Offer(t.Context(), x.db, x.id("t1"), 1); err != nil || !ok {
				t.Fatalf("offer = %v, %v", ok, err)
			}
			between(x)
			x.lostForGood("t1", 0)
			if err := x.follow(); err != nil {
				t.Fatal(err)
			}
			if end, times := x.endedAs(); times != 1 || !end.MayHaveRun || end.Reason != unattended.ReasonUnknown {
				t.Fatalf("told %d times: %+v", times, end)
			}
		})
	}
}

func (x *errandEnv) claimed(turn string) {
	x.t.Helper()
	x.claimedWith(turn, nil)
}

func (x *errandEnv) claimedWith(turn string, history []historyEntry) {
	x.t.Helper()
	w, err := x.svc.unattendedWork(context.Background(), x.conv, []int64{1})
	if err != nil || w == nil {
		x.t.Fatalf("work = %+v, %v", w, err)
	}
	tx, err := x.db.Begin()
	if err != nil {
		x.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, _, err := unattended.Claim(context.Background(), tx, *w, x.acct(x.owner.id).Identity, x.id(turn), submissionOf(turnRequest{Inputs: []int64{1}, Prompt: "run it", History: history}), time.Now()); err != nil {
		x.t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		x.t.Fatal(err)
	}
}

func TestATurnWhoseWorkCantBeReadHasUnknownEffects(t *testing.T) {
	x := newErrandEnv(t, nil)
	body := x.body("t1", 1)
	x.sql(`ALTER TABLE errands RENAME TO errands_away`)
	if d := done(x.turn(x.conv, body)); d.Status != cliworker.StatusFailed || !d.EffectsUnknown {
		t.Fatalf("done = %+v", d)
	}
	if n := x.runs(); n != 0 {
		t.Fatalf("the CLI ran %d times", n)
	}
}
