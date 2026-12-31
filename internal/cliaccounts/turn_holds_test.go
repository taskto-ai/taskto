//go:build unix

package cliaccounts

import (
	"context"
	"net/http"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/instancelimits"
)

func (x *errandEnv) ordinary(turn string) turnBody {
	return turnBody{Turn: turn, CLI: "claude", Model: "default", Prompt: "hello"}
}

func (x *errandEnv) staysAtOne(slots *instancelimits.Counter, when string) {
	x.t.Helper()
	for until := time.Now().Add(400 * time.Millisecond); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
		if n := slots.Held(); n != 1 {
			x.t.Fatalf("%d slots held %s", n, when)
		}
	}
}

func (x *errandEnv) runningOrdinary() (cut context.CancelFunc, ended chan cliworker.Event) {
	x.t.Helper()
	x.scenario(clitest.Scenario{SleepMS: 20000})
	ctx, cancel := context.WithCancel(x.t.Context())
	ended = x.inBackground(ctx, x.ordinary("t1"))
	eventually(x.t, "the CLI never started", func() bool { return x.runs() == 1 })
	return cancel, ended
}

func TestASlotStaysHeldWhileACutTurnRunsAndIsGivenBackOnce(t *testing.T) {
	x := newErrandEnv(t, nil)
	slots := x.slots(0)
	cut, ended := x.runningOrdinary()
	cut()
	x.ends(ended)
	x.staysAtOne(slots, "after the sidecar went away")
	again := x.inBackground(t.Context(), x.ordinary("t1"))
	x.staysAtOne(slots, "with a request that follows the turn again")
	other, err := slots.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	x.worker.Stop(x.id("t1"))
	x.ends(again)
	eventually(t, "the slot was never given back", func() bool { return slots.Held() == 1 })
	x.staysAtOne(slots, "that belong to another turn")
	other()
}

func TestASlotStaysHeldWhenTheFirstFollowerGivesUpOnTheWorker(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.svc.drainEvery = 10 * time.Millisecond
	slots := x.slots(0)
	cut, ended := x.runningOrdinary()
	x.relay.unreachable(true)
	cut()
	x.ends(ended)
	x.staysAtOne(slots, "after the first follower gave up on the worker")
	x.relay.unreachable(false)
	again := x.inBackground(t.Context(), x.ordinary("t1"))
	x.staysAtOne(slots, "with a request that follows the turn again")
	x.worker.Stop(x.id("t1"))
	x.ends(again)
	eventually(t, "the slot was never given back", func() bool { return slots.Held() == 0 })
}

func TestASlotOfAStartWhoseAnswerWasLostIsHeldUntilTheTurnIsOver(t *testing.T) {
	for how, lost := range map[string]error{"no answer": nil, "half an answer": cliworker.ErrBadReply} {
		for name, over := range map[string]func(x *errandEnv){
			"the turn ended":             func(x *errandEnv) { x.worker.Stop(x.id("t1")) },
			"the worker doesn't have it": func(x *errandEnv) { x.relay.forget(x.id("t1")) },
		} {
			t.Run(how+", "+name, func(t *testing.T) {
				x := newErrandEnv(t, nil)
				slots := x.slots(0)
				x.scenario(clitest.Scenario{SleepMS: 20000})
				put(x.relay, &x.relay.lostTold, true)
				put(x.relay, &x.relay.lostHow, lost)
				if code, events, _ := x.post(x.conv, "/cli/turn", x.ordinary("t1")); code == http.StatusOK && len(events) > 0 && done(events).Status == cliworker.StatusOK {
					t.Fatalf("turn = %+v", events)
				}
				x.staysAtOne(slots, "while the start's outcome is unknown")
				x.relay.unreachable(false)
				x.staysAtOne(slots, "while the turn runs")
				over(x)
				eventually(t, "the slot was never given back", func() bool { return slots.Held() == 0 })
			})
		}
	}
}

func TestATurnThatNeverStartedGivesItsSlotBack(t *testing.T) {
	x := newErrandEnv(t, nil)
	slots := x.slots(0)
	put(x.relay, &x.relay.refuses, true)
	if d := done(x.turn(x.conv, x.ordinary("t1"))); d.Status != cliworker.StatusFailed {
		t.Fatalf("done = %+v", d)
	}
	if n := slots.Held(); n != 0 {
		t.Fatalf("%d slots held", n)
	}
}

func TestATurnFollowedAgainAfterARestartIsCounted(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.slots(0)
	cut, ended := x.runningOrdinary()
	cut()
	x.ends(ended)
	x.svc.mu.Lock()
	x.svc.holds = map[string]*turnHold{}
	x.svc.mu.Unlock()
	slots := x.slots(1)
	again := x.inBackground(t.Context(), x.ordinary("t1"))
	eventually(t, "the running turn is not counted", func() bool { return slots.Held() == 1 })
	x.worker.Stop(x.id("t1"))
	x.ends(again)
	eventually(t, "the slot was never given back", func() bool { return slots.Held() == 0 })
}
