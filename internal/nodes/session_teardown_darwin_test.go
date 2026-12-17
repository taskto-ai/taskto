package nodes

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func noteGate(w *supervisorWorld) func(*os.File, int) (gateIdentity, error) {
	return func(_ *os.File, pid int) (gateIdentity, error) {
		w.launchd.note("gate")
		return gateIdentity{PID: 99, UID: 300, GID: 300}, nil
	}
}

func callIndex(t *testing.T, calls []string, call string) int {
	t.Helper()
	at := slices.Index(calls, call)
	if at < 0 {
		t.Fatalf("%q was never called: %v", call, calls)
	}
	return at
}

func TestTheAccountsAreCheckedAfterTheRuntimeDirectoryAndTheJobRemovalRightBeforeTheBootstrap(t *testing.T) {
	s, w := newSupervisorWorld(t)
	w.launchd.loaded = true
	w.launchd.plist = "/Users/p/Library/LaunchAgents/evil.plist"
	if _, err := s.startNode(context.Background(), 501, 20, noteGate(w)); err != nil {
		t.Fatal(err)
	}
	calls := w.launchd.snapshot()
	prepare, remove := callIndex(t, calls, "prepare-link"), callIndex(t, calls, "bootout gui/501/x")
	verify, bootstrap := callIndex(t, calls, "verify"), callIndex(t, calls, "bootstrap gui/501 "+testPlist)
	if prepare >= remove || remove >= verify || verify >= bootstrap {
		t.Fatalf("the accounts were not checked between the removal of the job and its bootstrap: %v", calls)
	}
}

func TestAContextThatEndsWhileTheAccountsAreCheckedStopsTheLaunchBeforeTheBootstrap(t *testing.T) {
	s, w := newSupervisorWorld(t)
	ctx, cancel := context.WithCancel(context.Background())
	w.onVerify = cancel
	var gates []int
	if _, err := s.startNode(ctx, 501, 20, fakeStartGate(&gates)); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	if w.launchd.called("bootstrap") != 0 || len(gates) != 0 || w.launchd.isLoaded() {
		t.Fatalf("a node was bootstrapped after the context ended: %v", w.launchd.snapshot())
	}
}

func TestTheReadinessRecordIsWrittenAfterTheGateIsHandedTheNodeAndNamesTheBoundProcesses(t *testing.T) {
	s, w := newSupervisorWorld(t)
	if _, err := s.startNode(context.Background(), 501, 20, noteGate(w)); err != nil {
		t.Fatal(err)
	}
	calls := w.launchd.snapshot()
	if callIndex(t, calls, "gate") > callIndex(t, calls, "ready") {
		t.Fatalf("the node was recorded as bound before the gate was handed it: %v", calls)
	}
	want := readinessRecord{CDHash: w.world.recorded, Node: nodeIdentity{PID: 4242, Start: "100.000001", Version: 7}, Daemon: testDaemonIdentity}
	if got := w.currentReady(); got == nil || *got != want {
		t.Fatalf("the record is %+v, want %+v", got, want)
	}
}

func TestNoReadinessRecordIsWrittenForANodeThatIsNotBoundOrWhoseGateDidNotStart(t *testing.T) {
	s, w := newSupervisorWorld(t)
	_, err := s.startNode(context.Background(), 501, 20, func(*os.File, int) (gateIdentity, error) { return gateIdentity{}, errors.New("no gate") })
	if err == nil || w.launchd.called("ready") != 0 || w.currentReady() != nil {
		t.Fatalf("%v %v", err, w.launchd.snapshot())
	}
	s, w = newSupervisorWorld(t)
	w.world.cdhash = "bad" + w.world.cdhash
	if _, err = s.startNode(context.Background(), 501, 20, noteGate(w)); !errors.Is(err, errNodeBinding) || w.launchd.called("ready") != 0 {
		t.Fatalf("%v %v", err, w.launchd.snapshot())
	}
}

func TestANodeWhoseReadinessCannotBeRecordedIsStoppedAndLeavesNothingBehind(t *testing.T) {
	s, w := newSupervisorWorld(t)
	w.readyErr = errors.New("disk full")
	_, err := s.startNode(context.Background(), 501, 20, noteGate(w))
	if !errors.Is(err, w.readyErr) || w.launchd.isLoaded() || w.currentReady() != nil || w.stopped != 1 {
		t.Fatalf("%v loaded %v stopped %d", err, w.launchd.isLoaded(), w.stopped)
	}
}

func TestAReadinessRecordOfAnEarlierRunIsRemovedBeforeAnyNodeIsStarted(t *testing.T) {
	s, w := newSupervisorWorld(t)
	w.readyRecord = &readinessRecord{}
	if _, err := s.startNode(context.Background(), 501, 20, noteGate(w)); err != nil {
		t.Fatal(err)
	}
	calls := w.launchd.snapshot()
	if callIndex(t, calls, "unready") > callIndex(t, calls, "bootstrap gui/501 "+testPlist) {
		t.Fatalf("%v", calls)
	}
}

func TestTheReadinessRecordIsRemovedWhenTheNodeIsKilledAndWhenItIsReleased(t *testing.T) {
	for name, end := range map[string]func(*sessionNode){
		"killed":   func(n *sessionNode) { _ = n.Kill() },
		"released": func(n *sessionNode) { _ = n.Release() },
	} {
		t.Run(name, func(t *testing.T) {
			s, w := newSupervisorWorld(t)
			child, err := s.startNode(context.Background(), 501, 20, noteGate(w))
			if err != nil || w.currentReady() == nil {
				t.Fatalf("%v", err)
			}
			end(child.(*sessionNode))
			if w.currentReady() != nil {
				t.Fatal("the record outlived the pair")
			}
		})
	}
}

func TestTheReadinessRecordIsRemovedWhenTheNodeExitsOnItsOwnAndThePairEnds(t *testing.T) {
	s, w := newSupervisorWorld(t)
	prepare := func(context.Context, uint32, uint32, uint32, uint32, string, *os.File, int) (*exec.Cmd, error) {
		return exec.Command("/bin/sleep", "60"), nil
	}
	done := make(chan error, 1)
	go func() {
		done <- runNodePairWith(context.Background(), 501, 20, 300, 300, "/Users/p", s.startNode, prepare, &pairRelay{})
	}()
	for w.launchd.called("ready") == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	if w.currentReady() == nil {
		t.Fatal("no record while the pair runs")
	}
	w.closeExited()
	select {
	case err := <-done:
		if !errors.Is(err, errNodeEnded) {
			t.Fatalf("%v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the pair did not end")
	}
	if w.currentReady() != nil || w.stopped != 1 {
		t.Fatalf("the record outlived the pair or the watcher was kept: stopped %d", w.stopped)
	}
}

func TestARecordOfAnEarlierRunIsClearedWhenARunEndsWithoutStartingANode(t *testing.T) {
	s, w := newSupervisorWorld(t)
	w.readyRecord = &readinessRecord{}
	w.found = false
	err := s.runWith(context.Background(), 501, 20, 300, 300, "/Users/p", &pairRelay{}, s.prepareGate)
	if !errors.Is(err, errUpdateRunning) || w.currentReady() != nil {
		t.Fatalf("%v", err)
	}
}

func stuckBootout(s *sessionSupervisor, w *supervisorWorld) (entered, cancelled *atomic.Int32) {
	entered, cancelled = new(atomic.Int32), new(atomic.Int32)
	s.job.within = func(ctx context.Context) toolFunc {
		return func(args ...string) (string, error) {
			if args[0] != "bootout" {
				return w.launchd.tool(args...)
			}
			entered.Add(1)
			select {
			case <-ctx.Done():
				cancelled.Add(1)
				return "", ctx.Err()
			case <-time.After(20 * time.Second):
				return w.launchd.tool(args...)
			}
		}
	}
	return entered, cancelled
}

func exitingGate(context.Context, uint32, uint32, uint32, uint32, string, *os.File, int) (*exec.Cmd, error) {
	return exec.Command("/bin/sh", "-c", "exit 0"), nil
}

func TestAPairWhoseNodeStopIsStuckEndsAtTheDeadlineAndTheStopIsCancelledBeforeItReturns(t *testing.T) {
	previous := pairStopWait
	pairStopWait = 100 * time.Millisecond
	t.Cleanup(func() { pairStopWait = previous })
	s, w := newSupervisorWorld(t)
	entered, cancelled := stuckBootout(s, w)
	done := make(chan error, 1)
	go func() {
		done <- runNodePairWith(context.Background(), 501, 20, 300, 300, "/Users/p", s.startNode, exitingGate, &pairRelay{})
	}()
	select {
	case err := <-done:
		if !errors.Is(err, errPairStopTimeout) {
			t.Fatalf("%v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the pair waited for a stop that never ended")
	}
	if entered.Load() != 1 || cancelled.Load() != 1 {
		t.Fatalf("the stop was entered %d times and cancelled %d times before the pair returned", entered.Load(), cancelled.Load())
	}
	calls := len(w.launchd.snapshot())
	time.Sleep(150 * time.Millisecond)
	if after := len(w.launchd.snapshot()); after != calls {
		t.Fatalf("launchctl was called again after the pair returned: %v", w.launchd.snapshot()[calls:])
	}
}

func TestAPairClosesTheWatcherAndThePeerWhateverTheOutcome(t *testing.T) {
	previous := pairStopWait
	pairStopWait = 100 * time.Millisecond
	t.Cleanup(func() { pairStopWait = previous })
	for name, run := range map[string]func(s *sessionSupervisor, w *supervisorWorld){
		"the stop times out": func(s *sessionSupervisor, w *supervisorWorld) { stuckBootout(s, w) },
		"the gate exits":     func(*sessionSupervisor, *supervisorWorld) {},
		"the node exits": func(s *sessionSupervisor, w *supervisorWorld) {
			go func() {
				for w.launchd.called("ready") == 0 {
					time.Sleep(5 * time.Millisecond)
				}
				w.closeExited()
			}()
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, w := newSupervisorWorld(t)
			run(s, w)
			gate := exitingGate
			if name == "the node exits" {
				gate = func(context.Context, uint32, uint32, uint32, uint32, string, *os.File, int) (*exec.Cmd, error) {
					return exec.Command("/bin/sleep", "60"), nil
				}
			}
			var node *sessionNode
			start := func(ctx context.Context, uid, gid uint32, startGate func(*os.File, int) (gateIdentity, error)) (nodeChild, error) {
				child, err := s.startNode(ctx, uid, gid, startGate)
				if n, ok := child.(*sessionNode); ok {
					node = n
				}
				return child, err
			}
			done := make(chan struct{})
			go func() {
				_ = runNodePairWith(context.Background(), 501, 20, 300, 300, "/Users/p", start, gate, &pairRelay{})
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(20 * time.Second):
				t.Fatal("the pair did not end")
			}
			if _, err := node.peer.Stat(); !errors.Is(err, os.ErrClosed) {
				t.Fatalf("the peer descriptor was left open: %v", err)
			}
			if w.stopped != 1 {
				t.Fatalf("the watcher was stopped %d times", w.stopped)
			}
		})
	}
}

func TestAWaitOnANodeEndsWhenItIsReleasedAndNeverBeforeItsExitOtherwise(t *testing.T) {
	s, w := newSupervisorWorld(t)
	child, err := s.startNode(context.Background(), 501, 20, noteGate(w))
	if err != nil {
		t.Fatal(err)
	}
	waited := make(chan error, 1)
	go func() { waited <- child.Wait() }()
	select {
	case err := <-waited:
		t.Fatalf("Wait returned while the node ran: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	_ = child.(*sessionNode).Release()
	select {
	case err := <-waited:
		if !errors.Is(err, errNodeEnded) {
			t.Fatalf("%v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a released node left its Wait blocked")
	}
}
