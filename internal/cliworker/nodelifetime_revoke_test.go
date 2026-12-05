//go:build unix

package cliworker_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func TestNodeRevocationStopsWhatRunsAtOnceWithoutTheGrace(t *testing.T) {
	for name, tunnelUp := range map[string]bool{"tunnel up": true, "tunnel down": false} {
		t.Run(name, func(t *testing.T) {
			tunnel := newFakeTunnel(tunnelUp)
			h, timers, d, stop := graceHarness(t, tunnel)
			defer stop()
			turn := h.start(t, nspec("revoked", 1, cliworker.Claude, "x"))
			pid := callPID(t, d, cliworker.Claude)
			tunnel.stop()
			if done := last(waitDone(t, turn, 20*time.Second)); done.Status != cliworker.StatusStopped {
				t.Fatalf("done = %+v", done)
			}
			eventually(t, "the process to be gone", func() bool { return !alive(pid) })
			timers.mu.Lock()
			defer timers.mu.Unlock()
			for _, c := range timers.armed {
				if len(c) != 0 {
					t.Fatal("the grace fired")
				}
			}
		})
	}
}

func TestNodeRevocationAdmitsNoTurnAndNoLoginAfterwards(t *testing.T) {
	tunnel := newFakeTunnel(true)
	h, _, _, stop := graceHarness(t, tunnel)
	defer stop()
	h.start(t, nspec("before", 1, cliworker.Claude, "x"))
	tunnel.stop()
	eventually(t, "the worker to refuse new turns", func() bool {
		_, err := h.w.StartNode(inConversation(nspec("after", 1, cliworker.Claude, "x"), 9))
		return errors.Is(err, cliworker.ErrRevoked)
	})
	if _, err := h.w.StartLogin(nacct(1), cliworker.Claude, ""); !errors.Is(err, cliworker.ErrRevoked) {
		t.Fatalf("a login was admitted after the revocation: %v", err)
	}
}

func TestNodeRevocationReachesAWatcherThatWasAttachedAfterTheStopAndAContextThatEndedWithIt(t *testing.T) {
	for name, cancelled := range map[string]bool{"live context": false, "ended context": true} {
		t.Run(name, func(t *testing.T) {
			h := newNode(t, nil)
			h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60_000})
			turn := h.start(t, nspec("late", 1, cliworker.Claude, "x"))
			tunnel := newFakeTunnel(true)
			tunnel.stop()
			ctx, cancel := context.WithCancel(context.Background())
			if cancelled {
				cancel()
			}
			defer cancel()
			if err := h.w.WatchTunnel(ctx, tunnel); err != nil {
				t.Fatal(err)
			}
			if done := last(waitDone(t, turn, 20*time.Second)); done.Status != cliworker.StatusStopped {
				t.Fatalf("done = %+v", done)
			}
		})
	}
}

func TestNodeRevocationDuringTheGraceStopsAtOnceAndReturns(t *testing.T) {
	tunnel := newFakeTunnel(true)
	h, timers, _, _ := graceHarness(t, tunnel)
	turn := h.start(t, nspec("mid", 1, cliworker.Claude, "x"))
	tunnel.set(false, true)
	eventually(t, "the grace timer", func() bool { return timers.count() == 1 })
	tunnel.stop()
	if done := last(waitDone(t, turn, 20*time.Second)); done.Status != cliworker.StatusStopped {
		t.Fatalf("done = %+v", done)
	}
}

func TestNodeRevocationThatMeetsTheEndOfTheContextStillRevokes(t *testing.T) {
	for name, up := range map[string]bool{"tunnel up": true, "tunnel down": false} {
		t.Run(name, func(t *testing.T) {
			for i := range 24 {
				timers := &manualTimers{}
				h := newNode(t, func(m *cliworker.NodeMode, _ *cliworker.Config) { m.Timer = timers.timer })
				h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
				tunnel := newFakeTunnel(up)
				ctx, cancel := context.WithCancel(context.Background())
				tunnel.afterState = func() {
					tunnel.stop()
					cancel()
				}
				if err := h.w.WatchTunnel(ctx, tunnel); err != nil {
					t.Fatal(err)
				}
				cancel()
				if _, err := h.w.StartNode(nspec("late", 1, cliworker.Claude, "x")); !errors.Is(err, cliworker.ErrRevoked) {
					t.Fatalf("round %d: the worker admitted a turn: %v", i, err)
				}
			}
		})
	}
}
