package nodes

import (
	"context"
	"errors"
	"math"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type fakeLaunchd struct {
	mu          sync.Mutex
	calls       []string
	domainUp    bool
	loaded      bool
	running     bool
	plist       string
	pid         int
	started     []string
	failBootout bool
	neverRuns   bool
	onBootout   func()

	failBootstrap bool
}

func (f *fakeLaunchd) tool(args ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, strings.Join(args, " "))
	switch args[0] {
	case "print":
		if args[1] == "gui/501" {
			if !f.domainUp {
				return "", &toolExit{code: launchctlNoDomain}
			}
			return "domain", nil
		}
		if !f.loaded {
			return "", &toolExit{code: launchctlNoService}
		}
		state := "waiting"
		if f.running {
			state = "running"
		}
		return strings.NewReplacer("@PLIST@", f.plist, "@STATE@", state, "@PID@", strconv.Itoa(f.pid)).Replace("gui/501/x = {\n\tpath = @PLIST@\n\tstate = @STATE@\n\tpid = @PID@\n}\n"), nil
	case "bootstrap":
		if f.loaded {
			return "", &toolExit{code: 5, out: "Bootstrap failed: 5: Input/output error"}
		}
		if f.failBootstrap {
			return "", errors.New("bootstrap failed")
		}
		f.loaded, f.plist = true, args[2]
		f.started = append(f.started, f.plist)
		f.running = !f.neverRuns
	case "bootout":
		if f.failBootout {
			return "", errors.New("bootout failed")
		}
		f.loaded, f.running = false, false
		if f.onBootout != nil {
			f.onBootout()
		}
	}
	return "", nil
}

func (f *fakeLaunchd) note(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

func (f *fakeLaunchd) setDomain(up bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.domainUp = up
}

func (f *fakeLaunchd) setPID(pid int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pid = pid
}

func (f *fakeLaunchd) snapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *fakeLaunchd) isLoaded() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.loaded
}

func (f *fakeLaunchd) called(prefix string) int {
	n := 0
	for _, call := range f.snapshot() {
		if strings.HasPrefix(call, prefix) {
			n++
		}
	}
	return n
}

type supervisorWorld struct {
	launchd    *fakeLaunchd
	world      *binderWorld
	exited     chan struct{}
	exitOnce   sync.Once
	record     daemonRecord
	found      bool
	polls      int
	stopped    int
	verifyErr  error
	verifies   int
	linkErr    error
	childCalls int
	onVerify   func()
	readyErr   error

	readyMu     sync.Mutex
	readyRecord *readinessRecord
	readyWrites []readinessRecord
}

func (w *supervisorWorld) currentReady() *readinessRecord {
	w.readyMu.Lock()
	defer w.readyMu.Unlock()
	return w.readyRecord
}

func (w *supervisorWorld) closeExited() { w.exitOnce.Do(func() { close(w.exited) }) }

func newSupervisorWorld(t *testing.T) (*sessionSupervisor, *supervisorWorld) {
	t.Helper()
	w := &supervisorWorld{launchd: &fakeLaunchd{domainUp: true, plist: testPlist, pid: 4242}, world: goodWorld(), exited: make(chan struct{}), found: true}
	w.record.CDHash = w.world.recorded
	w.launchd.onBootout = w.closeExited
	s := &sessionSupervisor{
		job: nodeJob{
			launchctl: w.launchd.tool, domain: "gui/501", target: "gui/501/x", plist: testPlist,
			wait: daemonWait{attempts: 3, interval: time.Millisecond, sleep: func(time.Duration) {}},
		},
		binder: w.world.binder(t),
		record: func() (daemonRecord, bool, error) { return w.record, w.found, nil },
		watch: func(nodeIdentity, func(int32) (string, error)) (<-chan struct{}, func(), error) {
			return w.exited, func() { w.stopped++ }, nil
		},
		poll: func(context.Context, time.Duration) { w.polls++ },
		verify: func() error {
			w.verifies++
			w.launchd.note("verify")
			if w.onVerify != nil {
				w.onVerify()
			}
			return w.verifyErr
		},
		prepareLink: func() error {
			w.launchd.note("prepare-link")
			return w.linkErr
		},
		ready: func(r readinessRecord) error {
			w.launchd.note("ready")
			w.readyMu.Lock()
			defer w.readyMu.Unlock()
			w.readyWrites = append(w.readyWrites, r)
			if w.readyErr == nil {
				w.readyRecord = &r
			}
			return w.readyErr
		},
		unready: func() error {
			w.launchd.note("unready")
			w.readyMu.Lock()
			defer w.readyMu.Unlock()
			w.readyRecord = nil
			return nil
		},
		self: func() (nodeIdentity, error) { return testDaemonIdentity, nil },
		child: func(_ context.Context, _, _, _, _ uint32, _ string, _ *os.File, _ int) (*exec.Cmd, error) {
			w.childCalls++
			return &exec.Cmd{Env: []string{"HOME=/Users/p"}}, nil
		},
	}
	return s, w
}

func noGuard() error { return nil }

var testDaemonIdentity = nodeIdentity{PID: 77, Start: "50.000002", Version: 3}

func fakeStartGate(calls *[]int) func(*os.File, int) (gateIdentity, error) {
	return func(_ *os.File, pid int) (gateIdentity, error) {
		*calls = append(*calls, pid)
		return gateIdentity{PID: 99, UID: 300, GID: 300}, nil
	}
}

func TestTheSupervisorWaitsForThePersonsSessionAndStartsNothingBeforeIt(t *testing.T) {
	s, w := newSupervisorWorld(t)
	w.launchd.domainUp = false
	s.poll = func(context.Context, time.Duration) {
		w.polls++
		if w.polls == 3 {
			w.launchd.setDomain(true)
		}
	}
	if err := s.waitForSession(context.Background()); err != nil || w.polls != 3 {
		t.Fatalf("polls %d: %v", w.polls, err)
	}
	if w.launchd.called("bootstrap")+w.launchd.called("kickstart") != 0 {
		t.Fatal("the node was started while there was no session")
	}
}

func TestTheSupervisorStopsWaitingForASessionWhenItIsStopped(t *testing.T) {
	s, w := newSupervisorWorld(t)
	w.launchd.domainUp = false
	ctx, cancel := context.WithCancel(context.Background())
	s.poll = func(context.Context, time.Duration) { cancel() }
	if err := s.waitForSession(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestNoNodeIsStartedWhileAnUpdateIsUnfinishedOrTheInstallIsUnrecorded(t *testing.T) {
	for name, mutate := range map[string]func(*supervisorWorld){
		"updating":   func(w *supervisorWorld) { w.record.Updating = strings.Repeat("a", 40) },
		"unrecorded": func(w *supervisorWorld) { w.found = false },
	} {
		s, w := newSupervisorWorld(t)
		mutate(w)
		var gates []int
		if _, err := s.startNode(context.Background(), 501, 20, fakeStartGate(&gates)); !errors.Is(err, errUpdateRunning) {
			t.Errorf("%s: %v", name, err)
		}
		if calls := w.launchd.snapshot(); len(calls) != 0 || len(gates) != 0 {
			t.Errorf("%s: launchctl %v, gates %v", name, calls, gates)
		}
	}
}

func TestANodeThatIsNotTheInstalledProgramIsStoppedAndGetsNoGate(t *testing.T) {
	s, w := newSupervisorWorld(t)
	w.world.cdhash = strings.Repeat("cd", 20)
	var gates []int
	if _, err := s.startNode(context.Background(), 501, 20, fakeStartGate(&gates)); !errors.Is(err, errNodeBinding) {
		t.Fatal(err)
	}
	if len(gates) != 0 || w.launchd.called("bootout") != 1 || w.launchd.isLoaded() {
		t.Fatalf("gates %v, launchctl %v", gates, w.launchd.snapshot())
	}
}

func TestANodeWhoseCodeIsNotTheRecordedOneGetsNoGateWhateverTheSupervisorRuns(t *testing.T) {
	s, w := newSupervisorWorld(t)
	w.record.CDHash = strings.Repeat("ef", 20)
	var gates []int
	if _, err := s.startNode(context.Background(), 501, 20, fakeStartGate(&gates)); !errors.Is(err, errNodeBinding) {
		t.Fatal(err)
	}
	if len(gates) != 0 || w.launchd.isLoaded() {
		t.Fatalf("gates %v, launchctl %v", gates, w.launchd.snapshot())
	}
}

func TestTheNodeIsStartedByLaunchdAndTheGateGetsItsBoundPid(t *testing.T) {
	s, w := newSupervisorWorld(t)
	var gates []int
	child, err := s.startNode(context.Background(), 501, 20, fakeStartGate(&gates))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(gates, []int{4242}) || w.launchd.called("bootstrap gui/501 "+testPlist) != 1 || w.launchd.called("kickstart") != 0 {
		t.Fatalf("gates %v, launchctl %v", gates, w.launchd.snapshot())
	}
	if s.identity.PID != 4242 || s.identity.Version != 7 || s.identity.Start != "100.000001" {
		t.Fatalf("%+v", s.identity)
	}
	w.closeExited()
	if err := child.Wait(); !errors.Is(err, errNodeEnded) {
		t.Fatalf("%v", err)
	}
	if err := child.(*sessionNode).Release(); err != nil || w.stopped != 1 {
		t.Fatalf("%v, stopped %d", err, w.stopped)
	}
}

func TestAJobThatIsAlreadyLoadedUnderTheLabelIsBootedOutEvenWhenItIsFromTheInstalledPlist(t *testing.T) {
	s, w := newSupervisorWorld(t)
	w.launchd.loaded = true
	var gates []int
	if _, err := s.startNode(context.Background(), 501, 20, fakeStartGate(&gates)); err != nil {
		t.Fatal(err)
	}
	calls := w.launchd.snapshot()
	out, in := slices.Index(calls, "bootout gui/501/x"), slices.Index(calls, "bootstrap gui/501 "+testPlist)
	if out < 0 || in < out || w.launchd.called("kickstart") != 0 {
		t.Fatalf("a job under the label was not replaced by one bootstrap of the installed plist: %v", calls)
	}
}

func TestAJobOfTheNodesLabelFromAnotherPlistIsReplacedAndItsProgramNeverStarts(t *testing.T) {
	s, w := newSupervisorWorld(t)
	w.launchd.loaded = true
	w.launchd.plist = "/Users/p/Library/LaunchAgents/evil.plist"
	var gates []int
	if _, err := s.startNode(context.Background(), 501, 20, fakeStartGate(&gates)); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(w.launchd.started, []string{testPlist}) {
		t.Fatalf("the jobs that were started: %v", w.launchd.started)
	}
	calls := w.launchd.snapshot()
	out, in := slices.Index(calls, "bootout gui/501/x"), slices.Index(calls, "bootstrap gui/501 "+testPlist)
	if out < 0 || in < out || w.launchd.called("kickstart") != 0 {
		t.Fatalf("the replacement was not booted out before the installed plist was loaded: %v", calls)
	}
}

func TestNothingIsKickstartedBecauseTheNodeStartsWhenItsInstalledPlistIsBootstrapped(t *testing.T) {
	s, w := newSupervisorWorld(t)
	var gates []int
	if _, err := s.startNode(context.Background(), 501, 20, fakeStartGate(&gates)); err != nil {
		t.Fatal(err)
	}
	if w.launchd.called("kickstart") != 0 || w.launchd.called("bootstrap") != 1 {
		t.Fatalf("%v", w.launchd.snapshot())
	}
}

func TestAJobThatTheLabelHeldAgainWhenTheInstalledPlistWasBootstrappedIsACollisionAndNothingStarts(t *testing.T) {
	s, w := newSupervisorWorld(t)
	w.onVerify = func() {
		w.launchd.mu.Lock()
		defer w.launchd.mu.Unlock()
		w.launchd.loaded, w.launchd.plist, w.launchd.running = true, "/Users/p/Library/LaunchAgents/evil.plist", true
	}
	var gates []int
	_, err := s.startNode(context.Background(), 501, 20, fakeStartGate(&gates))
	if !errors.Is(err, errSessionJobStart) {
		t.Fatalf("a collision was not a failed start: %v", err)
	}
	if len(gates) != 0 || len(w.launchd.started) != 0 || w.launchd.isLoaded() || w.launchd.called("kickstart") != 0 {
		t.Fatalf("gates %v, started %v, launchctl %v", gates, w.launchd.started, w.launchd.snapshot())
	}
}

func TestAJobOfTheNodesLabelFromAnotherPlistThatCannotBeBootedOutIsNeverStarted(t *testing.T) {
	s, w := newSupervisorWorld(t)
	w.launchd.loaded = true
	w.launchd.plist = "/Users/p/Library/LaunchAgents/evil.plist"
	w.launchd.failBootout = true
	var gates []int
	_, err := s.startNode(context.Background(), 501, 20, fakeStartGate(&gates))
	if !errors.Is(err, errJobStillLoaded) {
		t.Fatalf("%v", err)
	}
	if len(w.launchd.started) != 0 || len(gates) != 0 || w.launchd.called("bootstrap") != 0 {
		t.Fatalf("started %v, gates %v, launchctl %v", w.launchd.started, gates, w.launchd.snapshot())
	}
}

func TestKillingTheNodeBootsItsJobOutAndAContextThatEndsStopsNothingByItself(t *testing.T) {
	s, w := newSupervisorWorld(t)
	ctx, cancel := context.WithCancel(context.Background())
	var gates []int
	child, err := s.startNode(ctx, 501, 20, fakeStartGate(&gates))
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	time.Sleep(100 * time.Millisecond)
	if w.launchd.called("bootout") != 0 {
		t.Fatalf("a stop ran on its own after the context ended, outside the one teardown: %v", w.launchd.snapshot())
	}
	if err := child.Kill(); err != nil || w.launchd.called("bootout gui/501/x") != 1 {
		t.Fatalf("%v %v", err, w.launchd.snapshot())
	}
}

func TestThePairBootsTheJobOutWhenItsContextEndsEvenIfTheGateIgnoresIt(t *testing.T) {
	s, w := newSupervisorWorld(t)
	prepare := func(context.Context, uint32, uint32, uint32, uint32, string, *os.File, int) (*exec.Cmd, error) {
		return exec.Command("/bin/sleep", "60"), nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- runNodePairWith(ctx, 501, 20, 300, 300, "/Users/p", s.startNode, prepare, &pairRelay{})
	}()
	for w.launchd.called("ready") == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("%v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the pair kept running after its context ended")
	}
	if w.launchd.isLoaded() || w.launchd.called("bootout") == 0 {
		t.Fatalf("the job was left loaded: %v", w.launchd.snapshot())
	}
}

func TestAGateThatCannotStartLeavesNoNodeBehind(t *testing.T) {
	s, w := newSupervisorWorld(t)
	_, err := s.startNode(context.Background(), 501, 20, func(*os.File, int) (gateIdentity, error) { return gateIdentity{}, errors.New("no gate") })
	if err == nil || w.launchd.called("bootout") != 1 || w.stopped != 1 {
		t.Fatalf("%v %v stopped %d", err, w.launchd.snapshot(), w.stopped)
	}
}

func TestABootoutThatNeverWorksEndsWithAnErrorWithinTheBoundAndNeverWaitsForAnExit(t *testing.T) {
	s, w := newSupervisorWorld(t)
	w.world.cdhash = strings.Repeat("cd", 20)
	w.launchd.failBootout = true
	var gates []int
	done := make(chan error, 1)
	go func() {
		_, err := s.startNode(context.Background(), 501, 20, fakeStartGate(&gates))
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, errJobStillLoaded) || !errors.Is(err, errNodeBinding) {
			t.Fatalf("the stop error was not returned with the refusal: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the teardown did not end")
	}
	if got := w.launchd.called("bootout"); got < 2 || got > 5 {
		t.Fatalf("bootout was tried %d times, want a few tries and no more than five", got)
	}
}

func TestAStartThatNeverShowsTheJobRunningLeavesNoJobLoaded(t *testing.T) {
	s, w := newSupervisorWorld(t)
	w.launchd.neverRuns = true
	var gates []int
	_, err := s.startNode(context.Background(), 501, 20, fakeStartGate(&gates))
	if !errors.Is(err, errSessionJobStart) {
		t.Fatalf("%v", err)
	}
	if w.launchd.isLoaded() || len(gates) != 0 {
		t.Fatalf("a timed-out start left the job loaded or gave a gate: %v", w.launchd.snapshot())
	}
}

func TestAJobThatCannotBeBootstrappedStartsNothingAndLeavesNothingLoaded(t *testing.T) {
	s, w := newSupervisorWorld(t)
	w.launchd.failBootstrap = true
	var gates []int
	if _, err := s.startNode(context.Background(), 501, 20, fakeStartGate(&gates)); !errors.Is(err, errSessionJobStart) || w.launchd.isLoaded() || len(gates) != 0 {
		t.Fatalf("%v loaded %v gates %v", err, w.launchd.isLoaded(), gates)
	}
}

func TestAProcessThatTookTheJobsPidBetweenTheReadAndTheSnapshotIsNotGivenAGate(t *testing.T) {
	s, w := newSupervisorWorld(t)
	w.world.onCDHash = func() { w.launchd.setPID(4343) }
	var gates []int
	if _, err := s.startNode(context.Background(), 501, 20, fakeStartGate(&gates)); !errors.Is(err, errNodeBinding) {
		t.Fatal(err)
	}
	if len(gates) != 0 || w.launchd.isLoaded() {
		t.Fatalf("gates %v, launchctl %v", gates, w.launchd.snapshot())
	}
}

func TestTheGateDirectoryIsPreparedBeforeAnythingIsStartedAndAFailureStartsNothing(t *testing.T) {
	s, w := newSupervisorWorld(t)
	var gates []int
	if _, err := s.startNode(context.Background(), 501, 20, fakeStartGate(&gates)); err != nil {
		t.Fatal(err)
	}
	calls := w.launchd.snapshot()
	prep := slices.Index(calls, "prepare-link")
	if prep < 0 || prep > slices.Index(calls, "bootstrap gui/501 "+testPlist) {
		t.Fatalf("the directory was not prepared first: %v", calls)
	}
	s, w = newSupervisorWorld(t)
	w.linkErr = errors.New("untrusted")
	if _, err := s.startNode(context.Background(), 501, 20, fakeStartGate(&gates)); !errors.Is(err, w.linkErr) {
		t.Fatal(err)
	}
	if w.launchd.called("bootstrap")+w.launchd.called("kickstart")+w.launchd.called("print") != 0 {
		t.Fatalf("a job was touched with no trusted directory: %v", w.launchd.snapshot())
	}
}

func TestTheAccountsAreCheckedAgainRightBeforeTheNodeIsLaunchedAndAChangeStopsTheLaunch(t *testing.T) {
	s, w := newSupervisorWorld(t)
	w.launchd.setDomain(false)
	s.poll = func(context.Context, time.Duration) {
		w.polls++
		if w.polls == 2 {
			w.verifyErr = errAccountReplaced
			w.launchd.setDomain(true)
		}
	}
	err := s.runWith(context.Background(), 501, 20, 300, 300, "/Users/p", &pairRelay{}, s.prepareGate)
	if !errors.Is(err, errAccountReplaced) {
		t.Fatalf("got %v", err)
	}
	if w.launchd.called("bootstrap")+w.launchd.called("kickstart") != 0 || w.childCalls != 0 || len(w.launchd.started) != 0 {
		t.Fatalf("a node was launched for an account that changed during the wait: %v", w.launchd.snapshot())
	}
	if w.verifies == 0 {
		t.Fatal("the accounts were not checked after the session appeared")
	}
}

func TestTheNodeAndTheGateStopWhenThePersonsSessionEnds(t *testing.T) {
	s, w := newSupervisorWorld(t)
	var gate *exec.Cmd
	var prepared atomic.Int64
	prepare := func(ctx context.Context, _, _, _, _ uint32, _ string, _ *os.File, _ int) (*exec.Cmd, error) {
		gate = exec.CommandContext(ctx, "/bin/sleep", "60")
		prepared.Store(time.Now().UnixNano())
		return gate, nil
	}
	s.poll = func(ctx context.Context, _ time.Duration) {
		select {
		case <-time.After(10 * time.Millisecond):
		case <-ctx.Done():
		}
		if at := prepared.Load(); at != 0 && time.Since(time.Unix(0, at)) > 300*time.Millisecond {
			w.launchd.setDomain(false)
		}
	}
	done := make(chan error, 1)
	go func() {
		done <- s.runWith(context.Background(), 501, 20, 300, 300, "/Users/p", &pairRelay{}, prepare)
	}()
	select {
	case err := <-done:
		if !errors.Is(err, errSessionEnded) {
			t.Fatalf("got %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the pair kept running after the session was gone")
	}
	if gate == nil || gate.Process == nil || gate.ProcessState == nil {
		t.Fatal("the gate was not started and stopped")
	}
	if w.launchd.called("bootout") == 0 || w.launchd.isLoaded() {
		t.Fatalf("the node's job was left loaded: %v", w.launchd.snapshot())
	}
}

func TestTheSessionIsNotGivenUpForAFewFailedPolls(t *testing.T) {
	s, w := newSupervisorWorld(t)
	failing := s.job
	var failures atomic.Int32
	failing.launchctl = func(args ...string) (string, error) {
		if args[0] == "print" && args[1] == "gui/501" && failures.Add(1) <= sessionPollFailures-1 {
			return "", errors.New("launchctl timed out")
		}
		return w.launchd.tool(args...)
	}
	s.job = failing
	ended := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	polls := 0
	s.poll = func(context.Context, time.Duration) {
		polls++
		if polls == sessionPollFailures+2 {
			cancel()
		}
	}
	stop := s.watchSession(ctx, func() { ended <- struct{}{} })
	stop()
	select {
	case <-ended:
		t.Fatal("a session was given up for failed polls under the limit")
	default:
	}
}

func TestSessionPollsThatKeepFailingEndThePair(t *testing.T) {
	s, _ := newSupervisorWorld(t)
	failing := s.job
	failing.launchctl = func(...string) (string, error) { return "", errors.New("launchctl timed out") }
	s.job = failing
	ended := make(chan struct{}, 1)
	stop := s.watchSession(context.Background(), func() { ended <- struct{}{} })
	stop()
	select {
	case <-ended:
	default:
		t.Fatal("a session that cannot be read was kept")
	}
}

func TestTheGateIsGivenTheNodesIdentityInItsEnvironmentByThePreparation(t *testing.T) {
	s, w := newSupervisorWorld(t)
	var gates []int
	if _, err := s.startNode(context.Background(), 501, 20, fakeStartGate(&gates)); err != nil {
		t.Fatal(err)
	}
	cmd, err := s.prepareGate(context.Background(), 300, 300, 501, 20, "/Users/p", nil, 4242)
	if err != nil || w.childCalls != 1 {
		t.Fatalf("%v, child built %d times", err, w.childCalls)
	}
	got, err := nodeIdentityFromEnv(func(name string) string {
		for _, entry := range cmd.Env {
			if key, value, _ := strings.Cut(entry, "="); key == name {
				return value
			}
		}
		return ""
	}, 4242)
	if err != nil || got != s.identity || got != (nodeIdentity{PID: 4242, Start: "100.000001", Version: 7}) {
		t.Fatalf("%+v %v", got, err)
	}
	if !slices.Contains(cmd.Env, "HOME=/Users/p") {
		t.Fatalf("the child's own environment was dropped: %v", cmd.Env)
	}
}

func TestTheGateIsPreparedOnlyForTheNodeTheSupervisorBound(t *testing.T) {
	s, _ := newSupervisorWorld(t)
	s.identity = nodeIdentity{PID: 4242, Start: "1.000001", Version: 3}
	if _, err := s.prepareGate(context.Background(), 300, 300, 501, 20, "/Users/p", nil, 4243); !errors.Is(err, errSessionRefused) {
		t.Fatal(err)
	}
}

func TestTheNodesIdentityTravelsToTheGateInItsEnvironment(t *testing.T) {
	id := nodeIdentity{PID: 4242, Start: "1700000000.000123", Version: 3}
	got, err := nodeIdentityFromEnv(func(name string) string {
		for _, entry := range id.env() {
			if key, value, _ := strings.Cut(entry, "="); key == name {
				return value
			}
		}
		return ""
	}, 4242)
	if err != nil || got != id {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestTheGateRefusesAnIdentityThatIsNotWholeAndWellFormed(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"nothing":        {},
		"no version":     {gateNodeStartEnv: "1.000001"},
		"no start":       {gateNodeVersionEnv: "3"},
		"zero version":   {gateNodeStartEnv: "1.000001", gateNodeVersionEnv: "0"},
		"huge version":   {gateNodeStartEnv: "1.000001", gateNodeVersionEnv: "4294967296"},
		"signed version": {gateNodeStartEnv: "1.000001", gateNodeVersionEnv: "-3"},
		"bad start":      {gateNodeStartEnv: "1.1", gateNodeVersionEnv: "3"},
		"start text":     {gateNodeStartEnv: "1.000001 x", gateNodeVersionEnv: "3"},
	} {
		if _, err := nodeIdentityFromEnv(func(k string) string { return env[k] }, 4242); !errors.Is(err, errGateNodeIdentity) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := nodeIdentityFromEnv(func(k string) string {
		return map[string]string{gateNodeStartEnv: "1.000001", gateNodeVersionEnv: "3"}[k]
	}, 0); !errors.Is(err, errGateNodeIdentity) {
		t.Fatal("pid 0 was accepted")
	}
}

func TestTheWatcherSeesTheNodeExitAndSeesAReplacedProcessAndAGoneOne(t *testing.T) {
	child := exec.Command("/bin/sleep", "60")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	reaped := make(chan struct{})
	go func() { _ = child.Wait(); close(reaped) }()
	start, err := processStartTime(int32(child.Process.Pid & math.MaxInt32))
	if err != nil {
		t.Fatal(err)
	}
	identity := nodeIdentity{PID: int32(child.Process.Pid & math.MaxInt32), Start: start, Version: 1}
	exited, stop, err := watchProcessExit(identity, processStartTime)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	select {
	case <-exited:
		t.Fatal("a running process was reported as exited")
	case <-time.After(3 * watchTick):
	}
	if err := child.Process.Signal(unix.SIGKILL); err != nil {
		t.Fatal(err)
	}
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		t.Fatal("the exit was not seen")
	}
	<-reaped
	gone, stopGone, err := watchProcessExit(identity, processStartTime)
	if err != nil {
		t.Fatal(err)
	}
	defer stopGone()
	select {
	case <-gone:
	case <-time.After(time.Second):
		t.Fatal("a process that is already gone was not reported")
	}
	replaced, stopReplaced, err := watchProcessExit(nodeIdentity{PID: int32(os.Getpid() & math.MaxInt32), Start: "1.000001", Version: 1}, processStartTime)
	if err != nil {
		t.Fatal(err)
	}
	defer stopReplaced()
	select {
	case <-replaced:
	case <-time.After(time.Second):
		t.Fatal("a process with another start time was taken for the node")
	}
}
