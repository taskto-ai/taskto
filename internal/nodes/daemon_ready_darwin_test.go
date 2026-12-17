package nodes

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestAnUpdateIsNotDoneUntilTheSupervisorHasRecordedTheBoundNode(t *testing.T) {
	f, h := installedFake(t)
	f.noReady = true
	err := updateDaemonOn(h)
	if !errors.Is(err, errPairNotReady) {
		t.Fatalf("got %v", err)
	}
	if len(f.jobs) != 0 {
		t.Fatalf("the stack was not stopped: %v", f.jobs)
	}
	if f.record.Updating == "" || f.record.CDHash == f.program {
		t.Fatalf("an update with no bound node is recorded as done: %+v", f.record)
	}
	f.noReady = false
	if err = updateDaemonOn(h); err != nil {
		t.Fatalf("the update run again: %v", err)
	}
	if f.ready == nil || f.ready.CDHash != f.program {
		t.Fatalf("%+v", f.ready)
	}
}

func TestTheReadinessRecordCountsOnlyForTheInstalledProgramAndForProcessesThatAreAliveWithTheSameIdentity(t *testing.T) {
	for name, damage := range map[string]func(f *fakeDaemon){
		"another program":           func(f *fakeDaemon) { f.ready.CDHash = strings.Repeat("ab", 20) },
		"another node pid":          func(f *fakeDaemon) { f.ready.Node.PID++ },
		"another daemon pid":        func(f *fakeDaemon) { f.ready.Daemon.PID++ },
		"the node's pid was reused": func(f *fakeDaemon) { f.epoch[int(f.ready.Node.PID)]++ },
		"the node's pid has another pid version": func(f *fakeDaemon) {
			f.ready.Node.Version++
		},
		"the daemon's pid was reused": func(f *fakeDaemon) { f.epoch[int(f.ready.Daemon.PID)]++ },
		"no record":                   func(f *fakeDaemon) { f.ready = nil },
		"an unreadable record":        func(f *fakeDaemon) { f.readyErr = errors.New("invalid readiness record") },
	} {
		t.Run(name, func(t *testing.T) {
			f, h := installedFake(t)
			cdhash := f.record.CDHash
			if err := h.pairReady(h.launchctl, f.record, cdhash); err != nil {
				t.Fatalf("a good pair was refused: %v", err)
			}
			damage(f)
			if err := h.pairReady(h.launchctl, f.record, cdhash); !errors.Is(err, errPairNotReady) || !errors.Is(err, errDaemonNotRunning) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestTheSameProgramIsNotAlreadyInstalledWhileTheSupervisorHasRecordedNoBoundNode(t *testing.T) {
	f, h := installedFake(t)
	f.stale["same"] = true
	f.ready = nil
	var out bytes.Buffer
	h.out = &out
	if err := updateDaemonOn(h); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "already") || !slices.Contains(f.calls, "commit") {
		t.Fatalf("reported %q, calls %v", out.String(), f.calls)
	}
}

func TestAPairWithNoSessionNeedsNoReadinessRecord(t *testing.T) {
	f, h := installedFake(t)
	f.session = false
	delete(f.jobs, sessionJob)
	f.ready = nil
	if err := h.pairReady(h.launchctl, f.record, f.record.CDHash); err != nil {
		t.Fatal(err)
	}
}

func TestTheWaitForThePairEndsWithinItsOneDeadlineWhenLaunchctlStalls(t *testing.T) {
	f, h := installedFake(t)
	var stalled atomic.Int32
	h.within = func(ctx context.Context) toolFunc {
		return func(...string) (string, error) {
			stalled.Add(1)
			<-ctx.Done()
			return "", ctx.Err()
		}
	}
	h.pairWait = daemonWait{attempts: 1000, interval: time.Hour, budget: 100 * time.Millisecond, sleep: time.Sleep}
	begun := time.Now()
	done := make(chan error, 1)
	go func() { done <- h.awaitPair(f.record, f.record.CDHash) }()
	select {
	case err := <-done:
		if !errors.Is(err, errDaemonNotRunning) {
			t.Fatalf("%v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a stalled launchctl held the wait past its deadline")
	}
	if stalled.Load() == 0 || time.Since(begun) > 2*time.Second {
		t.Fatalf("stalled probes %d, took %v", stalled.Load(), time.Since(begun))
	}
}

func TestEverySleepOfTheWaitForThePairIsCutToTheBudgetThatIsLeft(t *testing.T) {
	f, h := installedFake(t)
	f.ready = nil
	h.within = func(context.Context) toolFunc { return f.launchctl }
	var longest time.Duration
	h.pairWait = daemonWait{attempts: 100000, interval: time.Hour, budget: 150 * time.Millisecond, sleep: func(d time.Duration) {
		longest = max(longest, d)
		time.Sleep(min(d, 2*time.Millisecond))
	}}
	begun := time.Now()
	if err := h.awaitPair(f.record, f.record.CDHash); err == nil {
		t.Fatal("a pair with no readiness record was ready")
	}
	if longest == 0 || longest > 150*time.Millisecond || time.Since(begun) > 3*time.Second {
		t.Fatalf("the longest sleep was %v, the wait took %v", longest, time.Since(begun))
	}
}

func TestACodeSigningProbeFailureIsNotEvidenceThatTheDaemonExited(t *testing.T) {
	f, h := installedFake(t)
	f.lingering[daemonJob] = true
	h.running = func(int) (string, error) { return "", errors.New("csops failed") }
	if err := h.stopStack(f.record); !errors.Is(err, errDaemonStillRunning) {
		t.Fatalf("a daemon whose probe fails was taken for gone: %v", err)
	}
}

func TestADaemonIsGoneWhenItsPidIsGoneOrHasAnotherStartTimeOrPidVersion(t *testing.T) {
	captured := nodeIdentity{PID: 500, Start: "10.000001", Version: 4}
	for name, probe := range map[string]struct {
		identity nodeIdentity
		err      error
		gone     bool
	}{
		"the pid is gone":                        {err: errNoProcess, gone: true},
		"the pid is another process":             {identity: nodeIdentity{PID: 500, Start: "11.000001", Version: 4}, gone: true},
		"the pid has another version":            {identity: nodeIdentity{PID: 500, Start: "10.000001", Version: 5}, gone: true},
		"the same process":                       {identity: captured},
		"the process cannot be read":             {err: errors.New("proc_info failed")},
		"an error that is not a missing process": {err: unix.EPERM},
	} {
		t.Run(name, func(t *testing.T) {
			h := daemonHost{
				wait:     daemonWait{attempts: 3, sleep: func(time.Duration) {}},
				identify: func(int) (nodeIdentity, error) { return probe.identity, probe.err },
			}
			err := h.awaitGone(captured)
			if probe.gone && err != nil {
				t.Fatalf("%v", err)
			}
			if !probe.gone && !errors.Is(err, errDaemonStillRunning) {
				t.Fatalf("a daemon that was not shown to have exited was taken for gone: %v", err)
			}
		})
	}
}

func TestAnInspectionFailureOfTheDaemonBeforeItIsStoppedIsAnErrorAndTheStackIsStillStopped(t *testing.T) {
	f, h := installedFake(t)
	f.printFailOnce = map[string]error{daemonJob: &toolExit{code: -1}}
	err := h.stopStack(f.record)
	var exit *toolExit
	if !errors.As(err, &exit) {
		t.Fatalf("the failure to read the daemon was swallowed: %v", err)
	}
	if len(f.jobs) != 0 {
		t.Fatalf("a stack that could not be inspected was left running: %v", f.jobs)
	}
}

func TestAProcessThatCannotBeIdentifiedBeforeTheStopIsAnError(t *testing.T) {
	f, h := installedFake(t)
	failure := errors.New("proc_info failed")
	h.identify = func(int) (nodeIdentity, error) { return nodeIdentity{}, failure }
	if err := h.stopStack(f.record); !errors.Is(err, failure) {
		t.Fatalf("got %v", err)
	}
}

func TestTheRecordFilesAnUninstallRemovesIncludeTheReadinessRecord(t *testing.T) {
	for _, name := range []string{daemonRecordName, readinessName, stateLockName, daemonLockName} {
		if !slices.Contains(ownedRecordNames, name) {
			t.Errorf("%s is not removed by an uninstall", name)
		}
	}
}

func TestTheReadinessRecordIsWholeBeforeItIsKeptOrTrusted(t *testing.T) {
	good := readinessRecord{CDHash: strings.Repeat("ab", 20), Node: nodeIdentity{PID: 4242, Start: "100.000001", Version: 7}, Daemon: nodeIdentity{PID: 77, Start: "50.000002", Version: 3}}
	if !good.valid() {
		t.Fatal("a whole record was refused")
	}
	for name, damage := range map[string]func(r *readinessRecord){
		"no program":         func(r *readinessRecord) { r.CDHash = "" },
		"an upper-case hash": func(r *readinessRecord) { r.CDHash = strings.ToUpper(r.CDHash) },
		"no node":            func(r *readinessRecord) { r.Node = nodeIdentity{} },
		"pid one":            func(r *readinessRecord) { r.Node.PID = 1 },
		"no version":         func(r *readinessRecord) { r.Daemon.Version = 0 },
		"a start of text":    func(r *readinessRecord) { r.Daemon.Start = "soon" },
		"one process":        func(r *readinessRecord) { r.Daemon.PID = r.Node.PID },
	} {
		damaged := good
		damage(&damaged)
		if damaged.valid() {
			t.Errorf("%s was accepted", name)
		}
	}
}
