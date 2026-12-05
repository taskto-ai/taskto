//go:build unix

package cliworker_test

import (
	"errors"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
)

func pauseNextLaunch(t *testing.T) (reached <-chan struct{}, release func()) {
	t.Helper()
	arrived := make(chan struct{})
	gate := make(chan struct{})
	first := make(chan struct{}, 1)
	first <- struct{}{}
	restore := cliworker.SetLaunchPauseForTest(func() {
		select {
		case <-first:
			close(arrived)
			<-gate
		default:
		}
	})
	t.Cleanup(restore)
	var once bool
	return arrived, func() {
		if !once {
			once = true
			close(gate)
		}
	}
}

func awaitRevoked(t *testing.T, h *nodeHarness) {
	t.Helper()
	eventually(t, "the worker to refuse new turns", func() bool {
		_, err := h.w.StartNode(inConversation(nspec("probe", 1, cliworker.Claude, "x"), 9))
		return errors.Is(err, cliworker.ErrRevoked)
	})
}

func TestNodeRevocationLaunchesNoProcessForATurnThatWasAdmittedButNotStarted(t *testing.T) {
	tunnel := newFakeTunnel(true)
	h, _, _, stop := graceHarness(t, tunnel)
	defer stop()
	reached, release := pauseNextLaunch(t)
	defer release()
	turn := h.start(t, nspec("admitted", 1, cliworker.Claude, "x"))
	select {
	case <-reached:
	case <-time.After(10 * time.Second):
		t.Fatal("the turn did not reach its launch")
	}
	tunnel.stop()
	awaitRevoked(t, h)
	release()
	if done := last(waitDone(t, turn, 20*time.Second)); done.Status != cliworker.StatusStopped {
		t.Fatalf("done = %+v", done)
	}
	if n := h.w.ProcessesStartedForTest(); n != 0 {
		t.Fatalf("a revoked turn started %d processes", n)
	}
}

func TestNodeRevocationLaunchesNoProcessForALoginThatWasAdmittedButNotStarted(t *testing.T) {
	tunnel := newFakeTunnel(true)
	h, _, _, stop := graceHarness(t, tunnel)
	defer stop()
	reached, release := pauseNextLaunch(t)
	defer release()
	type result struct {
		l   *cliworker.Login
		err error
	}
	started := make(chan result, 1)
	go func() {
		l, err := h.w.StartLogin(nacct(1), cliworker.Claude, "")
		started <- result{l, err}
	}()
	select {
	case <-reached:
	case <-time.After(10 * time.Second):
		t.Fatal("the login did not reach its launch")
	}
	tunnel.stop()
	awaitRevoked(t, h)
	release()
	r := <-started
	if r.err != nil {
		t.Fatal(r.err)
	}
	eventually(t, "the login to end", func() bool { return r.l.Info().State.Final() })
	if n := h.w.ProcessesStartedForTest(); n != 0 {
		t.Fatalf("a revoked login started %d processes", n)
	}
}

func TestNodeRevocationEndsALoginThatIsRunningAtOnceWithoutTheGrace(t *testing.T) {
	tunnel := newFakeTunnel(true)
	h, timers, _, stop := graceHarness(t, tunnel)
	defer stop()
	l, err := h.w.StartLogin(nacct(1), cliworker.Claude, "")
	if err != nil {
		t.Fatal(err)
	}
	if info := l.Info(); info.State != cliworker.LoginWaiting {
		t.Fatalf("the login was not waiting for its code: %+v", info)
	}
	tunnel.stop()
	eventually(t, "the login to end", func() bool { return l.Info().State.Final() })
	timers.mu.Lock()
	defer timers.mu.Unlock()
	for _, c := range timers.armed {
		if len(c) != 0 {
			t.Fatal("the grace fired")
		}
	}
}
