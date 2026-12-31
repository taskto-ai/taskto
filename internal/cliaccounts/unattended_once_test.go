//go:build unix

package cliaccounts

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/unattended"
)

func (x *errandEnv) recordedEnd(turn string) {
	x.t.Helper()
	eventually(x.t, "the end was never recorded", func() bool { _ = x.follow(); s, _ := x.state(turn); return s == "ended" })
}

func (x *errandEnv) forgetStops() {
	x.svc.mu.Lock()
	defer x.svc.mu.Unlock()
	x.svc.stops = map[string]time.Time{}
}

func TestAReplayWhoseWorkIsGoneNeverRunsAgain(t *testing.T) {
	for name, flagged := range map[string]bool{"flagged": true, "not flagged": false} {
		t.Run(name, func(t *testing.T) {
			x := newErrandEnv(t, nil)
			x.runsOK("t1", 1)
			x.recordedEnd("t1")
			x.sql(`DELETE FROM errands`)
			if err := unattended.Sweep(t.Context(), x.db); err != nil {
				t.Fatal(err)
			}
			x.relay.forget(x.id("t1"))
			again := x.body("t1", 1)
			again.Replay, again.Unattended = true, flagged
			if d := done(x.turn(x.conv, again)); d.Status != cliworker.StatusFailed || !d.EffectsUnknown {
				t.Fatalf("replay = %+v", d)
			}
			if n := x.runs(); n != 1 {
				t.Fatalf("the errand ran %d times", n)
			}
		})
	}
}

func TestAnUnattendedSubmissionWhoseWorkCantBeFoundIsRefused(t *testing.T) {
	x := newErrandEnv(t, nil)
	body := x.body("t1", 99)
	body.Unattended = true
	if d := done(x.turn(x.conv, body)); d.Status != cliworker.StatusFailed || d.Text != unattendedNoWork {
		t.Fatalf("done = %+v", d)
	}
	x.svc.SetUnattended()
	if d := done(x.turn(x.conv, body)); d.Status != cliworker.StatusFailed || d.Text != unattendedNoWork {
		t.Fatalf("with no kinds = %+v", d)
	}
	if n := x.runs(); n != 0 {
		t.Fatalf("the CLI ran %d times", n)
	}
}

func TestAStartWhoseReplyWasLostIsTheSameLaunch(t *testing.T) {
	x := newErrandEnv(t, nil)
	put(x.relay, &x.relay.lostSays, 2)
	x.runsOK("t1", 1)
	x.recordedEnd("t1")
	eventually(t, "the start was not delivered three times as the same launch", func() bool {
		return slices.Equal(x.relay.begins(), []int{1, 1, 1})
	})
	if n := x.runs(); n != 1 {
		t.Fatalf("the CLI ran %d times", n)
	}
	if end, times := x.endedAs(); times != 1 || !end.MayHaveRun || end.Reason != "" || end.Status != string(cliworker.StatusOK) {
		t.Fatalf("told %d times: %+v", times, end)
	}
}

func TestAStartWhoseReplyNeverComesEndsTheTurn(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.scenario(clitest.Scenario{SleepMS: 20000})
	put(x.relay, &x.relay.lostSays, 1000)
	if d := done(x.turn(x.conv, x.body("t1", 1))); d.Status != cliworker.StatusStopped {
		t.Fatalf("done = %+v", d)
	}
	x.recordedEnd("t1")
	if end, _ := x.endedAs(); !end.MayHaveRun || end.Reason != unattended.ReasonUnknown {
		t.Fatalf("end = %+v", end)
	}
	if n := x.runs(); n > 1 {
		t.Fatalf("the CLI ran %d times", n)
	}
}

func TestAWorkerThatRestartsMakesNoLaunchOrStopUsableAgain(t *testing.T) {
	for name, stopped := range map[string]bool{"a used launch": false, "a stop": true} {
		t.Run(name, func(t *testing.T) {
			var cfg cliworker.Config
			x := newErrandEnv(t, func(c *cliworker.Config) { cfg = *c })
			x.scenario(clitest.Scenario{SleepMS: 20000})
			ctx, cut := context.WithCancel(t.Context())
			first := x.inBackground(ctx, x.body("t1", 1))
			eventually(t, "the CLI never started", func() bool { return x.runs() == 1 })
			eventually(t, "the start was never recorded", func() bool { s, _ := x.state("t1"); return s == "started" })
			if stopped {
				if err := x.withdraw(); err != nil {
					t.Fatal(err)
				}
			}
			cut()
			x.ends(first)
			x.worker.Close()
			again, err := cliworker.New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(again.Close)
			x.relay = &relayWorker{Worker: LocalWorker(again)}
			x.swappable().use(x.relay)
			x.forgetStops()
			if ok, err := unattended.Offer(t.Context(), x.db, x.id("t1"), 1); err != nil || ok {
				t.Fatalf("a used launch was authorized again: %v, %v", ok, err)
			}
			x.lostForGood("t1", 0)
			x.recordedEnd("t1")
			x.lostForGood("t1", 0)
			if end, times := x.endedAs(); times != 1 || !end.MayHaveRun {
				t.Fatalf("told %d times: %+v", times, end)
			}
			if len(again.KnownTurns()) != 0 {
				t.Fatalf("the new worker has %+v", again.KnownTurns())
			}
		})
	}
}

func TestAStopWhileTheTurnWaitsForASlotIsKeptForAReplay(t *testing.T) {
	x := newErrandEnv(t, nil)
	release, err := x.slots(1).Acquire()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cut := context.WithCancel(t.Context())
	first := x.inBackground(ctx, x.body("t1", 1))
	eventually(t, "the turn was never claimed", func() bool { s, _ := x.state("t1"); return s == "claimed" })
	if code, _, _ := x.post(x.conv, "/cli/stop", map[string]any{"turn": "t1"}); code != http.StatusNoContent {
		t.Fatalf("stop = %d", code)
	}
	cut()
	x.ends(first)
	release()
	x.forgetStops()
	if d := done(x.turn(x.conv, x.body("t1", 1))); d.Status == cliworker.StatusOK || d.EffectsUnknown {
		t.Fatalf("replay = %+v", d)
	}
	x.neverRan("t1", 0, cliworker.Event{}, unattended.ReasonStopped)
}

func (x *errandEnv) claimedAndLeft() (free func(), later func(time.Duration)) {
	x.t.Helper()
	free, err := x.slots(1).Acquire()
	if err != nil {
		x.t.Fatal(err)
	}
	var ahead atomic.Int64
	x.svc.clock = func() time.Time { return time.Now().Add(time.Duration(ahead.Load())) }
	ctx, cut := context.WithCancel(x.t.Context())
	first := x.inBackground(ctx, x.body("t1", 1))
	eventually(x.t, "the turn was never claimed", func() bool { s, _ := x.state("t1"); return s == "claimed" })
	cut()
	x.ends(first)
	return free, func(d time.Duration) {
		ahead.Store(int64(d))
		if err := x.follow(); err != nil {
			x.t.Fatal(err)
		}
	}
}

func TestAClaimedTurnThatWaitedLongForASlotStillStartsOnce(t *testing.T) {
	x := newErrandEnv(t, nil)
	free, later := x.claimedAndLeft()
	later(24 * time.Hour)
	if state, reason := x.state("t1"); state != "claimed" || reason != "" {
		t.Fatalf("the turn is %s, stopped for %q", state, reason)
	}
	free()
	x.runsOK("t1", 1)
	x.recordedEnd("t1")
	_ = x.turn(x.conv, x.body("t1", 1))
	if n := x.runs(); n != 1 {
		t.Fatalf("the CLI ran %d times", n)
	}
}

func TestATurnWhoseRequestGoesDuringAStartCheckRunsOnceWhenSentAgain(t *testing.T) {
	for name, c := range map[string]struct {
		asked  int64
		answer error
	}{
		"while the CLI is looked up":          {1, context.Canceled},
		"between the CLI and the account":     {1, nil},
		"while the account is being verified": {2, context.Canceled},
	} {
		t.Run(name, func(t *testing.T) {
			x := newErrandEnv(t, nil)
			ctx, cut := context.WithCancel(t.Context())
			defer cut()
			var asked atomic.Int64
			put(x.relay, &x.relay.eachAsked, func() error {
				if asked.Add(1) != c.asked {
					return nil
				}
				cut()
				return c.answer
			})
			x.ends(x.inBackground(ctx, x.body("t1", 1)))
			if n := asked.Load(); n != c.asked {
				t.Fatalf("the worker was asked for its CLIs %d times, want %d", n, c.asked)
			}
			put(x.relay, &x.relay.eachAsked, nil)
			if state, reason := x.state("t1"); state != "claimed" || reason != "" {
				t.Fatalf("the turn is %s, stopped for %q", state, reason)
			}
			if n := x.runs(); n != 0 {
				t.Fatalf("the CLI ran %d times for a request that went away", n)
			}
			x.runsOK("t1", 1)
			x.recordedEnd("t1")
			_ = x.turn(x.conv, x.body("t1", 1))
			if n := x.runs(); n != 1 {
				t.Fatalf("the CLI ran %d times", n)
			}
			if end, times := x.endedAs(); times != 1 || end.Reason != "" || end.Status != string(cliworker.StatusOK) {
				t.Fatalf("told %d times: %+v", times, end)
			}
		})
	}
}

func TestAClaimedTurnEndsWithItsWork(t *testing.T) {
	for name, over := range map[string]func(x *errandEnv) string{
		"a stop is owed": func(x *errandEnv) string {
			if err := x.withdraw(); err != nil {
				x.t.Fatal(err)
			}
			return "errand_over"
		},
		"its feature no longer allows it": func(x *errandEnv) string {
			x.sql(`UPDATE errands SET allowed = 0`)
			return ""
		},
	} {
		t.Run(name, func(t *testing.T) {
			x := newErrandEnv(t, nil)
			free, later := x.claimedAndLeft()
			reason := over(x)
			later(3 * time.Minute)
			free()
			if d := done(x.turn(x.conv, x.body("t1", 1))); d.Status == cliworker.StatusOK || d.EffectsUnknown {
				t.Fatalf("sent again = %+v", d)
			}
			if _, why := x.state("t1"); why == "" || reason != "" && why != reason {
				t.Fatalf("stopped for %q", why)
			}
			x.recordedEnd("t1")
			if n := x.runs(); n != 0 {
				t.Fatalf("the CLI ran %d times", n)
			}
		})
	}
}

func TestAccessThatComesBackDoesNotBringTheTurnBack(t *testing.T) {
	policyOf := func(x *errandEnv) *agentpolicy.Service {
		p := agentpolicy.New(x.db)
		p.OnSaved(x.svc.PolicySaved)
		return p
	}
	for name, c := range map[string]struct {
		away, back func(x *errandEnv)
		reason     string
	}{
		"owner disabled and enabled": {
			func(x *errandEnv) {
				x.sql(`UPDATE users SET disabled_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, x.owner.id)
			},
			func(x *errandEnv) { x.sql(`UPDATE users SET disabled_at = NULL WHERE id = ?`, x.owner.id) }, unattended.ReasonNotAllowed,
		},
		"policy denied and allowed": {
			func(x *errandEnv) {
				policytest.PutApprovals(x.t, policyOf(x), x.ws, x.owner.id, []string{"external"}, nil, "owner_may")
			},
			func(x *errandEnv) { policytest.PutApprovals(x.t, policyOf(x), x.ws, x.owner.id, nil, nil, "owner_may") }, string(agentpolicy.ReasonToolClass),
		},
	} {
		t.Run(name, func(t *testing.T) {
			x := newErrandEnv(t, nil)
			x.scenario(clitest.Scenario{Tool: touchFile})
			ended := x.inBackground(t.Context(), x.body("t1", 1))
			q := x.question()
			c.away(x)
			c.back(x)
			if err := x.allow(q.ID); !errors.Is(err, cliworker.ErrNoPermission) {
				t.Fatalf("answer = %v", err)
			}
			x.ends(ended)
			x.recordedEnd("t1")
			if end, _ := x.endedAs(); end.Reason != c.reason {
				t.Fatalf("end = %+v", end)
			}
		})
	}
}

func TestARefusedTurnIsOpenUntilTheWorkerConfirms(t *testing.T) {
	x := newErrandEnv(t, nil)
	put(x.relay, &x.relay.lostTold, true)
	if d := done(x.turn(x.conv, x.body("t1", 1))); d.Status == cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
	if s, reason := x.state("t1"); s != "claimed" || reason == "" {
		t.Fatalf("the turn is %s, %q while the worker still has it", s, reason)
	}
	if _, times := x.endedAs(); times != 0 {
		t.Fatal("the feature was told that the turn ended")
	}
	x.relay.unreachable(false)
	x.neverRan("t1", 0, cliworker.Event{}, unattended.ReasonUnavailable)
	if turn, ok := x.worker.Turn(x.id("t1")); !ok || !turn.Over() {
		t.Fatal("the worker still has the turn")
	}
}

func TestTheTurnOfADeletedOwnerIsEndedOnTheWorker(t *testing.T) {
	x := newErrandEnv(t, nil)
	const gone, identity = 9999, "0123456789abcdef0123456789abcdef"
	if _, _, err := x.worker.Start(cliworker.TurnSpec{ID: "gone", User: gone, Identity: identity, Installation: x.acct(x.owner.id).Installation, CLI: cliworker.Claude, Conversation: 1,
		Session: "00000000-0000-4000-8000-000000000001", Prompt: "work", Permissions: cliworker.Ask, AwaitsStart: true}); err != nil {
		t.Fatal(err)
	}
	x.sql(`INSERT INTO unattended_turns (kind, item, turn, identity, user_id, workspace_id, conversation_id, cli, model, account, login, state, stop_reason, created_at)
		VALUES ('errand', '7', 'gone', ?, ?, ?, 1, 'claude', 'default', 'claude.1', 1, 'claimed', 'not_allowed', 0)`, identity, gone, x.ws)
	eventually(t, "the turn stayed open", func() bool {
		_ = x.follow()
		return x.number(`SELECT count(*) FROM unattended_turns WHERE turn = 'gone' AND state = 'ended'`) == 1
	})
	if turn, ok := x.worker.Turn("gone"); !ok || !turn.Over() {
		t.Fatal("the turn was recorded as ended while the worker had it")
	}
}

func TestTwoRequestsOfOneTurnShareOneHold(t *testing.T) {
	for _, kind := range []string{"ordinary", "unattended"} {
		t.Run(kind, func(t *testing.T) {
			x := newErrandEnv(t, nil)
			slots := x.slots(0)
			x.scenario(clitest.Scenario{SleepMS: 20000})
			body := x.ordinary("t1")
			if kind == "unattended" {
				body = x.body("t1", 1)
			}
			first, cutFirst := context.WithCancel(t.Context())
			second, cutSecond := context.WithCancel(t.Context())
			a, b := x.inBackground(first, body), x.inBackground(second, body)
			eventually(t, "the CLI never started", func() bool { return x.runs() == 1 })
			x.staysAtOne(slots, "with two requests")
			cutFirst()
			x.ends(a)
			x.staysAtOne(slots, "after one of them went away")
			cutSecond()
			x.ends(b)
			x.staysAtOne(slots, "after both went away")
			x.worker.Stop(x.id("t1"))
			eventually(t, "the slot was never given back", func() bool { return slots.Held() == 0 })
			if n := x.number(`SELECT count(*) FROM usage_budget_reservations WHERE turn <> '' AND unknown = 0`); n != 0 {
				t.Fatalf("%d reservations are left", n)
			}
		})
	}
}

func (x *errandEnv) restartServer() {
	x.svc.mu.Lock()
	defer x.svc.mu.Unlock()
	x.svc.holds = map[string]*turnHold{}
}

func TestAfterARestartTheRunningTurnsAreHeldWithNoRequest(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.slots(0)
	cut, ended := x.runningOrdinary()
	cut()
	x.ends(ended)
	x.restartServer()
	slots := x.slots(0)
	if err := x.svc.RebuildHolds(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := slots.Held(); n != 1 {
		t.Fatalf("%d slots held", n)
	}
	if err := x.svc.RebuildHolds(t.Context()); err != nil {
		t.Fatal(err)
	}
	x.staysAtOne(slots, "after a second look")
	x.restartServer()
	slots = x.slots(0)
	x.svc.StartUnattended()
	eventually(t, "the server's start did not count the running turn", func() bool { return slots.Held() == 1 })
	x.staysAtOne(slots, "after the restart")
	x.worker.Stop(x.id("t1"))
	eventually(t, "the slot was never given back", func() bool { return slots.Held() == 0 })
}

func TestATurnThatFinishedWhileTheServerWasAwayIsSettledWithNoRequest(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.slots(0)
	x.svc.drainEvery = 10 * time.Millisecond
	x.scenario(clitest.Scenario{SleepMS: 1500})
	ctx, cut := context.WithCancel(t.Context())
	ended := x.inBackground(ctx, x.ordinary("t1"))
	eventually(t, "the CLI never started", func() bool { return x.runs() == 1 })
	x.relay.unreachable(true)
	cut()
	x.ends(ended)
	x.restartServer()
	eventually(t, "the turn went on", func() bool { turn, ok := x.worker.Turn(x.id("t1")); return ok && turn.Over() })
	x.sql(`INSERT INTO usage_budget_reservations (workspace_id, user_id, amount, expires_at, token, turn) VALUES (?, ?, 5, '2099-01-01T00:00:00.000Z', 'before', ?)`, x.ws, x.owner.id, x.id("t1"))
	if err := x.svc.RebuildHolds(t.Context()); err == nil {
		t.Fatal("the holds were rebuilt without the worker")
	}
	x.relay.unreachable(false)
	if err := x.svc.RebuildHolds(t.Context()); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the reservation was never settled", func() bool {
		return x.number(`SELECT count(*) FROM usage_budget_reservations`) == 0
	})
	if n := x.number(`SELECT coalesce(sum(turns), 0) FROM agent_usage_daily WHERE user_id = ?`, x.owner.id); n != 1 {
		t.Fatalf("%d turns are counted", n)
	}
}

func TestATurnEndedOnlyOnTheServerHoldsItsSlotUntilTheComputerConfirms(t *testing.T) {
	x := &errandEnv{turnEnv: newTurnEnv(t)}
	x.svc.holdEvery = 20 * time.Millisecond
	slots := x.slots(0)
	n := x.realNode(x.owner.id, clitest.Scenario{SleepMS: 600000})
	x.accountOnNode(n, "claude", cliworker.Claude, 1)
	n.mu.Lock()
	n.tamper = func(_ http.ResponseWriter, r *http.Request) bool {
		if strings.HasSuffix(r.URL.Path, "/stop") {
			panic(http.ErrAbortHandler)
		}
		return false
	}
	n.mu.Unlock()
	conv := x.conversation(x.owner)
	id := fmtID(conv, "t1")
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		x.post(conv, "/cli/turn", turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	}()
	eventually(t, "the turn never started", func() bool { return len(n.w.Activity(n.user)) != 0 && n.count(http.MethodGet, "/turns/") != 0 })
	x.post(conv, "/cli/stop", map[string]string{"turn": "t1"})
	<-ended
	if over, _, _, _ := x.rowState(id); !over {
		t.Fatal("the turn is still open here")
	}
	x.staysAtOne(slots, "before the computer confirmed")
	x.sql(`UPDATE node_turns SET stop_confirmed_at = 9 WHERE execution = ?`, id)
	eventually(t, "the slot was never given back", func() bool { return slots.Held() == 0 })
}

func TestATurnLeavesNoGapInItsEvents(t *testing.T) {
	x := newErrandEnv(t, nil)
	for n, e := range x.turn(x.conv, x.body("t1", 1)) {
		if e.Type == cliworker.EventReady {
			t.Errorf("the turn told of its launch: %+v", e)
		}
		if e.Seq != 0 && e.Seq != n+1 {
			t.Errorf("event %d has the number %d", n+1, e.Seq)
		}
	}
}

func TestATurnWithoutFilesRunsApartFromTheConversationsFolder(t *testing.T) {
	for _, files := range []bool{false, true} {
		x := newErrandEnv(t, nil)
		x.svc.SetUnattended(filesKind{files: files})
		x.runsOK("t1", 1)
		turn, ok := x.worker.Turn(x.id("t1"))
		if !ok || turn.Spec().NoFiles == files {
			t.Fatalf("with files %v the turn = %+v", files, turn.Spec())
		}
	}
}

func TestASecondRequestWaitsWhileTheFirstStartsTheTurn(t *testing.T) {
	x := newErrandEnv(t, nil)
	slots := x.slots(1)
	x.scenario(clitest.Scenario{SleepMS: 20000})
	var once sync.Once
	second := make(chan chan cliworker.Event, 1)
	x.svc.beforeServerStart = func() {
		once.Do(func() {
			second <- x.inBackground(t.Context(), x.ordinary("t1"))
			x.staysAtOne(slots, "while the turn starts")
		})
	}
	first := x.inBackground(t.Context(), x.ordinary("t1"))
	other := <-second
	eventually(t, "the CLI never started", func() bool { return x.runs() == 1 })
	x.staysAtOne(slots, "with both requests")
	x.worker.Stop(x.id("t1"))
	for _, ended := range []chan cliworker.Event{first, other} {
		if d := x.ends(ended); d.Status != cliworker.StatusStopped {
			t.Fatalf("done = %+v", d)
		}
	}
	eventually(t, "the slot was never given back", func() bool { return slots.Held() == 0 })
}

func TestARefusalOfWorkThatIsClaimedOwesTheStop(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.claimed("t1")
	x.sql(`UPDATE errands SET allowed = 0`)
	w, err := x.svc.unattendedWork(t.Context(), x.conv, []int64{1})
	if err != nil {
		t.Fatal(err)
	}
	u := &unattendedTurn{s: x.svc, p: x.askingAs(x.owner), work: *w, id: x.id("t1")}
	if err := u.claim(t.Context()); err == nil {
		t.Fatal("work that is over was claimed again")
	}
	if s, reason := x.state("t1"); s != "claimed" || reason != "errand_over" {
		t.Fatalf("the turn is %s, %q", s, reason)
	}
}

func TestAHoldIsGivenBackOnlyByItsOwn(t *testing.T) {
	x := newErrandEnv(t, nil)
	slots := x.slots(0)
	p := x.askingAs(x.owner)
	old, _ := x.svc.holdRunning(t.Context(), p, "t1")
	now, _ := x.svc.holdRunning(t.Context(), p, "t1")
	if n := slots.Held(); n != 1 {
		t.Fatalf("%d slots held after one took the other's place", n)
	}
	x.svc.endHold(t.Context(), old)
	if n := slots.Held(); n != 1 || !x.svc.holdsTurn("t1") {
		t.Fatalf("an old hold gave the new one back: %d slots", n)
	}
	x.svc.endHold(t.Context(), now)
	if n := slots.Held(); n != 0 {
		t.Fatalf("%d slots held", n)
	}
}

func TestATurnACrashLeftOnTheWorkerWithAnUndecidedStartIsEnded(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.claimed("t1")
	if _, _, err := x.worker.Start(cliworker.TurnSpec{ID: x.id("t1"), User: x.owner.id, Identity: x.acct(x.owner.id).Identity, Installation: x.acct(x.owner.id).Installation,
		CLI: cliworker.Claude, Conversation: x.conv, Session: "00000000-0000-4000-8000-000000000001", Prompt: "work", Permissions: cliworker.Ask, AwaitsStart: true}); err != nil {
		t.Fatal(err)
	}
	if ok, err := unattended.Offer(t.Context(), x.db, x.id("t1"), 1); err != nil || !ok {
		t.Fatalf("offer = %v, %v", ok, err)
	}
	x.neverRan("t1", 0, cliworker.Event{}, unattended.ReasonUnknown)
	if turn, ok := x.worker.Turn(x.id("t1")); !ok || !turn.Over() {
		t.Fatal("the worker still has the turn")
	}
}

func TestEveryEndOfAccessOwesTheStopInItsOwnTransaction(t *testing.T) {
	const denied, login = unattended.ReasonNotAllowed, unattended.ReasonLoginRequired
	for name, c := range map[string]struct {
		before, change, reason string
	}{
		"conversation archived":           {"", `UPDATE conversations SET archived_at = '2026-01-01T00:00:00.000Z' WHERE id = :conv`, denied},
		"conversation in the bin":         {"", `UPDATE conversations SET trashed_at = 1 WHERE id = :conv`, denied},
		"conversation's tools held":       {"", `UPDATE conversations SET tools_held = 1 WHERE id = :conv`, denied},
		"conversation deleted":            {"", `DELETE FROM conversations WHERE id = :conv`, denied},
		"participant added":               {"", `INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (:conv, :other, 'participant')`, denied},
		"reader made a participant":       {`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (:conv, :other, 'viewer')`, `UPDATE conversation_members SET role = 'participant' WHERE conversation_id = :conv`, denied},
		"owner disabled":                  {"", `UPDATE users SET disabled_at = '2026-01-01T00:00:00.000Z' WHERE id = :owner`, denied},
		"owner removed":                   {"", `DELETE FROM memberships WHERE user_id = :owner AND workspace_id = :ws`, denied},
		"workspace suspended":             {"", `INSERT INTO workspace_deletions (workspace_id, workspace_created_at, requested_at, purge_after) SELECT id, created_at, '2026-01-01T00:00:00.000Z', '2026-02-01T00:00:00.000Z' FROM workspaces WHERE id = :ws`, denied},
		"signed in again":                 {"", `UPDATE cli_accounts SET wait_login = wait_login + 1 WHERE user_id = :owner`, login},
		"login expired":                   {"", `UPDATE cli_accounts SET state = 'reconnect' WHERE user_id = :owner`, login},
		"login removed":                   {"", `DELETE FROM cli_accounts WHERE user_id = :owner`, login},
		"member put on shared":            {"", `INSERT INTO cli_member_modes (workspace_id, user_id, mode) VALUES (:ws, :owner, 'shared')`, login},
		"member moved to shared":          {`INSERT INTO cli_member_modes (workspace_id, user_id, mode) VALUES (:ws, :owner, 'own')`, `UPDATE cli_member_modes SET mode = 'shared' WHERE user_id = :owner`, login},
		"member's own mode removed":       {`INSERT INTO cli_workspace_modes (workspace_id, default_mode) VALUES (:ws, 'shared'); INSERT INTO cli_member_modes (workspace_id, user_id, mode) VALUES (:ws, :owner, 'own')`, `DELETE FROM cli_member_modes WHERE user_id = :owner`, login},
		"workspace put on shared":         {"", `INSERT INTO cli_workspace_modes (workspace_id, default_mode) VALUES (:ws, 'shared')`, login},
		"workspace moved to shared":       {`INSERT INTO cli_workspace_modes (workspace_id, default_mode) VALUES (:ws, 'own')`, `UPDATE cli_workspace_modes SET default_mode = 'shared' WHERE workspace_id = :ws`, login},
		"someone else disabled":           {"", `UPDATE users SET disabled_at = '2026-01-01T00:00:00.000Z' WHERE id = :other`, ""},
		"a reader added":                  {"", `INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (:conv, :other, 'viewer')`, ""},
		"limits reported":                 {"", `UPDATE cli_accounts SET limits_at = '2026-01-01T00:00:00.000Z' WHERE user_id = :owner`, ""},
		"conversation renamed":            {"", `UPDATE conversations SET title = 'x' WHERE id = :conv`, ""},
		"owner's own mode wins on shared": {`INSERT INTO cli_member_modes (workspace_id, user_id, mode) VALUES (:ws, :owner, 'own')`, `INSERT INTO cli_workspace_modes (workspace_id, default_mode) VALUES (:ws, 'shared')`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			x := newErrandEnv(t, nil)
			run := func(script string) {
				for query := range strings.SplitSeq(script, "; ") {
					if query == "" {
						continue
					}
					var args []any
					for _, a := range []struct {
						name string
						id   int64
					}{{"conv", x.conv}, {"other", x.other.id}, {"owner", x.owner.id}, {"ws", x.ws}} {
						if strings.Contains(query, ":"+a.name) {
							args = append(args, sql.Named(a.name, a.id))
						}
					}
					x.sql(query, args...)
				}
			}
			run(c.before)
			x.claimed("t1")
			run(c.change)
			if _, reason := x.state("t1"); reason != c.reason {
				t.Fatalf("the stop is %q, want %q", reason, c.reason)
			}
		})
	}
}
