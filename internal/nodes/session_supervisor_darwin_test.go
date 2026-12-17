package nodes

import (
	"context"
	"errors"
	"math"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type fakeLaunchd struct {
	mu       sync.Mutex
	calls    []string
	domainUp bool
	loaded   bool
	running  bool
	plist    string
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
		return strings.NewReplacer("@PLIST@", f.plist, "@STATE@", state).Replace("gui/501/x = {\n\tpath = @PLIST@\n\tstate = @STATE@\n\tpid = 4242\n}\n"), nil
	case "bootstrap":
		f.loaded = true
	case "kickstart":
		f.running = true
	case "bootout":
		f.loaded, f.running = false, false
	}
	return "", nil
}

func (f *fakeLaunchd) called(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, call := range f.calls {
		if strings.HasPrefix(call, prefix) {
			n++
		}
	}
	return n
}

type supervisorWorld struct {
	launchd *fakeLaunchd
	world   *binderWorld
	exited  chan struct{}
	record  daemonRecord
	found   bool
	polls   int
	stopped int
}

func newSupervisorWorld(t *testing.T) (*sessionSupervisor, *supervisorWorld) {
	t.Helper()
	w := &supervisorWorld{launchd: &fakeLaunchd{domainUp: true, plist: testPlist}, world: goodWorld(), exited: make(chan struct{}), found: true}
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
		poll:    func(context.Context, time.Duration) { w.polls++ },
		linkDir: "/nonexistent/gate",
	}
	return s, w
}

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
			w.launchd.domainUp = true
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
		if len(w.launchd.calls) != 0 || len(gates) != 0 {
			t.Errorf("%s: launchctl %v, gates %v", name, w.launchd.calls, gates)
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
	if len(gates) != 0 || w.launchd.called("bootout") != 1 || w.launchd.loaded {
		t.Fatalf("gates %v, launchctl %v", gates, w.launchd.calls)
	}
}

func TestTheNodeIsStartedByLaunchdAndTheGateGetsItsBoundPid(t *testing.T) {
	s, w := newSupervisorWorld(t)
	var gates []int
	child, err := s.startNode(context.Background(), 501, 20, fakeStartGate(&gates))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(gates, []int{4242}) || w.launchd.called("bootstrap gui/501") != 1 || w.launchd.called("kickstart -k gui/501/x") != 1 {
		t.Fatalf("gates %v, launchctl %v", gates, w.launchd.calls)
	}
	if s.identity.PID != 4242 || s.identity.Version != 7 || s.identity.Start != "100.000001" {
		t.Fatalf("%+v", s.identity)
	}
	close(w.exited)
	if err := child.Wait(); !errors.Is(err, errNodeEnded) || w.stopped != 1 {
		t.Fatalf("%v, stopped %d", err, w.stopped)
	}
}

func TestAJobThatIsLoadedAlreadyIsNotBootstrappedAgain(t *testing.T) {
	s, w := newSupervisorWorld(t)
	w.launchd.loaded = true
	var gates []int
	if _, err := s.startNode(context.Background(), 501, 20, fakeStartGate(&gates)); err != nil {
		t.Fatal(err)
	}
	if w.launchd.called("bootstrap") != 0 || w.launchd.called("kickstart -k") != 1 {
		t.Fatal(w.launchd.calls)
	}
}

func TestKillingTheNodeBootsItsJobOutAndStoppingTheSupervisorDoesToo(t *testing.T) {
	s, w := newSupervisorWorld(t)
	ctx, cancel := context.WithCancel(context.Background())
	var gates []int
	child, err := s.startNode(ctx, 501, 20, fakeStartGate(&gates))
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Kill(); err != nil || w.launchd.called("bootout gui/501/x") != 1 {
		t.Fatalf("%v %v", err, w.launchd.calls)
	}
	w.launchd.loaded = true
	cancel()
	deadline := time.Now().Add(5 * time.Second)
	for w.launchd.called("bootout gui/501/x") < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if w.launchd.called("bootout gui/501/x") < 2 {
		t.Fatal("the job was left loaded after the supervisor was stopped")
	}
}

func TestAGateThatCannotStartLeavesNoNodeBehind(t *testing.T) {
	s, w := newSupervisorWorld(t)
	_, err := s.startNode(context.Background(), 501, 20, func(*os.File, int) (gateIdentity, error) { return gateIdentity{}, errors.New("no gate") })
	if err == nil || w.launchd.called("bootout") != 1 || w.stopped != 1 {
		t.Fatalf("%v %v stopped %d", err, w.launchd.calls, w.stopped)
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
