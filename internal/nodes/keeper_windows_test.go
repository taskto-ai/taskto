package nodes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/winproc"
	"taskto.ai/taskto/internal/winsec"
)

func inAJob() string {
	var in int32
	ok, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob").Call(uintptr(windows.CurrentProcess()), 0, uintptr(unsafe.Pointer(&in)))
	if ok == 0 {
		return "unknown"
	}
	return strconv.FormatBool(in != 0)
}

func keeperChild() int {
	owner, err := winsec.UserSID(windows.GetCurrentProcessToken())
	if err != nil {
		return 3
	}
	state := &NodeState{Path: os.Getenv("TASKTO_KEEPER_STATE"), root: os.Getenv("TASKTO_KEEPER_ROOT"), owner: owner}
	host := keeperHost{
		state:      state,
		privileges: func() error { return nil },
		program:    func() (string, error) { return os.Getenv("TASKTO_KEEPER_PROGRAM"), nil },
		args:       strings.Fields(os.Getenv("TASKTO_KEEPER_ARGS")),
		wait:       10 * time.Second,
		first:      10 * time.Millisecond,
		limit:      40 * time.Millisecond,
		healthy:    time.Minute,
	}
	if err := os.WriteFile(filepath.Join(state.Path, "keeper-job.txt"), []byte(inAJob()), 0o600); err != nil {
		return 3
	}
	if err := runKeeper(context.Background(), host); err != nil {
		return 1
	}
	return 0
}

func keeperStub() int {
	dir, err := os.Getwd()
	if err != nil {
		return 3
	}
	write := func(name, text string) error {
		temp := filepath.Join(dir, name+".tmp")
		if err := os.WriteFile(temp, []byte(text), 0o600); err != nil {
			return err
		}
		return os.Rename(temp, filepath.Join(dir, name))
	}
	ctx, stop := watchKeeperParent(context.Background(), os.Getenv)
	defer stop()
	if write("canary.txt", os.Getenv("TASKTO_KEEPER_CANARY")) != nil || write("env.txt", strings.Join(os.Environ(), "\n")) != nil || write("node-job.txt", inAJob()) != nil || write("node.pid", strconv.Itoa(os.Getpid())) != nil {
		return 4
	}
	<-ctx.Done()
	return 0
}

func keeperCrash(code int) int {
	f, err := os.OpenFile("starts.txt", os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return 3
	}
	_, _ = f.WriteString("x\n")
	_ = f.Close()
	return code
}

func startKeeperChild(t *testing.T, state *NodeState, program string, args ...string) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "keeper-run")
	if len(args) == 0 {
		args = []string{"keeper-stub"}
	}
	cmd.Env = append(os.Environ(), "TASKTO_KEEPER_STATE="+state.Path, "TASKTO_KEEPER_ROOT="+state.root, "TASKTO_KEEPER_PROGRAM="+program, "TASKTO_KEEPER_ARGS="+strings.Join(args, " "), "TASKTO_KEEPER_CANARY=not-for-the-node")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return cmd
}

func waitKeeperPID(t *testing.T, state *NodeState, not uint32) uint32 {
	t.Helper()
	var pid uint32
	eventuallyWithin(t, 20*time.Second, "the node's process id", func() bool {
		data, err := os.ReadFile(filepath.Join(state.Path, "node.pid"))
		if err != nil {
			return false
		}
		var n uint32
		if _, err := fmt.Sscan(string(data), &n); err != nil || n == not {
			return false
		}
		pid = n
		return true
	})
	return pid
}

func processGone(pid uint32) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return true
	}
	defer func() { _ = windows.CloseHandle(h) }()
	result, _ := windows.WaitForSingleObject(h, 0)
	return result == windows.WAIT_OBJECT_0
}

func terminateProcess(t *testing.T, pid uint32) {
	t.Helper()
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	if err := windows.TerminateProcess(h, 1); err != nil {
		t.Fatal(err)
	}
}

func waitExit(t *testing.T, cmd *exec.Cmd) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(20 * time.Second):
		t.Fatal("the process did not end")
		return nil
	}
}

func keeperLog(t *testing.T, state *NodeState) string {
	t.Helper()
	data, _ := os.ReadFile(filepath.Join(state.Path, "logs", keeperLogName))
	return string(data)
}

func keeperRuns(t *testing.T, h keeperHost) bool {
	t.Helper()
	running, err := keeperRunning(h)
	if err != nil {
		t.Fatal(err)
	}
	return running
}

func fastKeeper(state *NodeState, program string, args ...string) keeperHost {
	return keeperHost{
		state: state, privileges: func() error { return nil },
		program: func() (string, error) { return program, nil }, args: args,
		first: time.Millisecond, limit: 5 * time.Millisecond, healthy: time.Hour,
	}
}

func TestWindowsKeeperRestartsAKilledNodeWithAMinimalEnvironmentAndTheMarkerStopsIt(t *testing.T) {
	state := windowsUserState(t)
	stub := windowsProgram(t, state, "stub.exe")
	keeper := startKeeperChild(t, state, stub)
	first := waitKeeperPID(t, state, 0)
	canary, err := os.ReadFile(filepath.Join(state.Path, "canary.txt"))
	if err != nil || len(canary) != 0 {
		t.Fatalf("the node saw the keeper's environment: %q %v", canary, err)
	}
	env, err := os.ReadFile(filepath.Join(state.Path, "env.txt"))
	lower := strings.ToLower(string(env))
	if err != nil || strings.Contains(string(env), "TASKTO_KEEPER") || !strings.Contains(lower, "systemroot=") || !strings.Contains(lower, strings.ToLower(parentPIDVar)+"="+strconv.Itoa(keeper.Process.Pid)) || !strings.Contains(lower, strings.ToLower(parentBornVar)+"=") {
		t.Fatalf("the node's environment: %q %v", env, err)
	}

	keeperJob, _ := os.ReadFile(filepath.Join(state.Path, "keeper-job.txt"))
	nodeJob, _ := os.ReadFile(filepath.Join(state.Path, "node-job.txt"))
	if string(keeperJob) == "unknown" || string(keeperJob) != string(nodeJob) {
		t.Fatalf("the node sits in a job the keeper made (keeper %q, node %q): the node's CLI jobs carry UI limits and cannot nest in it", keeperJob, nodeJob)
	}

	second := startKeeperChild(t, state, stub)
	if err := waitExit(t, second); err != nil {
		t.Fatalf("a second keeper did not leave quietly: %v", err)
	}
	if processGone(first) {
		t.Fatal("a second keeper ended the first one's node")
	}

	terminateProcess(t, first)
	next := waitKeeperPID(t, state, first)
	if !processGone(first) || processGone(next) {
		t.Fatalf("the killed node was not replaced: %d %d", first, next)
	}

	release, err := lockKeeper(keeperHost{state: state, wait: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if !processGone(next) {
		t.Fatal("the lock was given while the node still ran")
	}
	if err := waitExit(t, keeper); err != nil {
		t.Fatalf("the stopped keeper: %v", err)
	}
	if !keeperRuns(t, keeperHost{state: state}) {
		t.Fatal("the keeper lock is not held by the one who stopped the keeper")
	}
	third := startKeeperChild(t, state, stub)
	if err := waitExit(t, third); err != nil {
		t.Fatalf("a keeper started while the lock is held: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(state.Path, keeperStopName)); err == nil {
		t.Fatal("the stop marker was left behind")
	}
	release()
	if keeperRuns(t, keeperHost{state: state}) {
		t.Fatal("the keeper lock is still held after release")
	}
}

func TestWindowsKeeperStopTimesOutAndLeavesTheKeeperRunning(t *testing.T) {
	state := windowsUserState(t)
	held, err := state.policy().Lock(state.Path, keeperLockName)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	if _, err := lockKeeper(keeperHost{state: state, wait: 200 * time.Millisecond}); !errors.Is(err, errKeeperStillRunning) {
		t.Fatalf("stopping a keeper that does not stop: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(state.Path, keeperStopName)); err == nil {
		t.Fatal("a failed stop left its marker, which would end the keeper at its next start")
	}
}

func TestWindowsKeeperAMarkerLeftBeforeItStartedEndsItAtOnce(t *testing.T) {
	state := windowsUserState(t)
	stub := windowsProgram(t, state, "stub.exe")
	marker, err := stopMarker()
	if err != nil {
		t.Fatal(err)
	}
	if err := state.policy().WriteNew(state.Path, keeperStopName, marker); err != nil {
		t.Fatal(err)
	}
	if err := runKeeper(t.Context(), fastKeeper(state, stub, "keeper-stub")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(state.Path, "node.pid")); err == nil {
		t.Fatal("a node was started although a stop was asked for")
	}
}

func TestWindowsKeeperWaitsForABusyFolderInsteadOfEnding(t *testing.T) {
	state := windowsUserState(t)
	free := busyFolder(t, state.Path)
	ended := make(chan error, 1)
	go func() {
		ended <- runKeeper(t.Context(), fastKeeper(state, filepath.Join(state.Path, "missing.exe"), "keeper-stub"))
	}()
	select {
	case err := <-ended:
		t.Fatalf("the keeper ended because a folder was busy: %v", err)
	case <-time.After(3 * time.Second):
	}
	free()
	select {
	case err := <-ended:
		if !errors.Is(err, errKeeperProgram) {
			t.Fatalf("the keeper did not go on to its program: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the keeper did not go on after the folder was free")
	}
	if !strings.Contains(keeperLog(t, state), errKeeperProgram.Error()) {
		t.Fatal("the keeper ended without saying why")
	}
}

func TestWindowsKeeperStopsWaitingForABusyFolderWhenItIsCanceled(t *testing.T) {
	state := windowsUserState(t)
	defer busyFolder(t, state.Path)()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := runKeeper(ctx, fastKeeper(state, "unused")); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsKeeperExitEndsTheNodeThatWatchesIt(t *testing.T) {
	state := windowsUserState(t)
	stub := windowsProgram(t, state, "stub.exe")
	keeper := startKeeperChild(t, state, stub)
	pid := waitKeeperPID(t, state, 0)
	if err := keeper.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = keeper.Wait()
	eventuallyWithin(t, 15*time.Second, "the node to end with a killed keeper", func() bool { return processGone(pid) })
}

func TestWindowsKeeperParentWatchFollowsOnlyTheKeeperItWasToldAbout(t *testing.T) {
	born, err := winproc.Identify(windows.CurrentProcess(), windows.GetCurrentProcessId())
	if err != nil {
		t.Fatal(err)
	}
	stamp := strconv.FormatUint(uint64(born.Created.HighDateTime)<<32|uint64(born.Created.LowDateTime), 10)
	pid := strconv.Itoa(os.Getpid())
	gone := exec.Command(os.Args[0], "-test.run=^$")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		env   map[string]string
		ended bool
	}{
		"not started by a keeper":  {map[string]string{}, false},
		"a live keeper":            {map[string]string{parentPIDVar: pid, parentBornVar: stamp}, false},
		"a keeper that has ended":  {map[string]string{parentPIDVar: strconv.Itoa(gone.Process.Pid), parentBornVar: stamp}, true},
		"a reused process id":      {map[string]string{parentPIDVar: pid, parentBornVar: "1"}, true},
		"an unreadable process id": {map[string]string{parentPIDVar: "x", parentBornVar: stamp}, true},
		"no creation time":         {map[string]string{parentPIDVar: pid}, true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			ctx, stop := watchKeeperParent(t.Context(), func(key string) string { return c.env[key] })
			defer stop()
			select {
			case <-ctx.Done():
				if !c.ended {
					t.Fatal("the node would end for a keeper that is still there")
				}
			case <-time.After(700 * time.Millisecond):
				if c.ended {
					t.Fatal("the node would stay for a keeper that is gone")
				}
			}
		})
	}
}

func TestWindowsKeeperStopsOnAPermanentFailureAndSaysWhy(t *testing.T) {
	state := windowsUserState(t)
	stub := windowsProgram(t, state, "stub.exe")
	for name, c := range map[string]struct {
		host func() keeperHost
		want error
		line string
	}{
		"the program is missing": {func() keeperHost {
			return fastKeeper(state, filepath.Join(state.Path, "missing.exe"))
		}, errKeeperProgram, "the node program is missing"},
		"the program is not an executable of ours": {func() keeperHost {
			return fastKeeper(state, filepath.Join(state.Path, "node.cmd"))
		}, errKeeperUntrusted, "not a trusted program"},
		"the node refuses to run": {func() keeperHost {
			return fastKeeper(state, stub, "keeper-stub-refuse")
		}, errKeeperRefused, "the node refused to run"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if err := runKeeper(ctx, c.host()); !errors.Is(err, c.want) {
				t.Fatalf("the keeper ended with %v, want %v", err, c.want)
			}
			if !strings.Contains(keeperLog(t, state), "keeper stopped: ") || !strings.Contains(keeperLog(t, state), c.line) {
				t.Fatalf("the log does not say why: %q", keeperLog(t, state))
			}
		})
	}
}

func TestWindowsKeeperKeepsRestartingANodeThatCrashesAndGivesUpOnAProgramThatCannotStart(t *testing.T) {
	state := windowsUserState(t)
	stub := windowsProgram(t, state, "stub.exe")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := runKeeper(ctx, fastKeeper(state, stub, "keeper-stub-crash")); err != nil {
		t.Fatalf("a crashing node must be retried until the keeper is stopped: %v", err)
	}
	starts, _ := os.ReadFile(filepath.Join(state.Path, "starts.txt"))
	if strings.Count(string(starts), "x") < 3 {
		t.Fatalf("the crashing node was started %d times", strings.Count(string(starts), "x"))
	}
	if err := state.policy().WriteNew(state.Path, "broken.exe", []byte("not a program")); err != nil {
		t.Fatal(err)
	}
	host := fastKeeper(state, filepath.Join(state.Path, "broken.exe"))
	if err := runKeeper(t.Context(), host); !errors.Is(err, errKeeperStart) {
		t.Fatalf("a program that never starts: %v", err)
	}
	if !strings.Contains(keeperLog(t, state), "could not be started") {
		t.Fatalf("the log does not say why: %q", keeperLog(t, state))
	}
}

func TestWindowsKeeperRefusesAnElevatedAccount(t *testing.T) {
	state := windowsUserState(t)
	refused := errors.New("elevated")
	host := fastKeeper(state, filepath.Join(state.Path, "stub.exe"))
	host.privileges = func() error { return refused }
	if err := runKeeper(t.Context(), host); !errors.Is(err, refused) {
		t.Fatalf("an elevated keeper: %v", err)
	}
	if _, err := os.Stat(filepath.Join(state.Path, "node.pid")); err == nil {
		t.Fatal("an elevated keeper started a node")
	}
}

func startedLongLived(t *testing.T) (uint32, uint64, *exec.Cmd) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	own := windows.GetCurrentProcessId()
	ownStamp, err := processStamp(windows.CurrentProcess(), own)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "keeper-stub")
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), fmt.Sprintf("%s=%d", parentPIDVar, own), fmt.Sprintf("%s=%d", parentBornVar, ownStamp))
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	pid := uint32(cmd.Process.Pid)
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	stamp, err := processStamp(handle, pid)
	if err != nil {
		t.Fatal(err)
	}
	eventuallyWithin(t, 20*time.Second, "the stand-in installer to be ready", func() bool {
		_, err := os.Stat(filepath.Join(cmd.Dir, "node.pid"))
		return err == nil
	})
	return pid, stamp, cmd
}

func writeStopMarker(t *testing.T, state *NodeState, body string) {
	t.Helper()
	_ = state.policy().Remove(state.Path, keeperStopName)
	if err := state.policy().WriteNew(state.Path, keeperStopName, []byte(body)); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsKeeperStopMarkerCountsOnlyWhileItsWriterLives(t *testing.T) {
	state := windowsUserState(t)
	h := keeperHost{state: state}
	pid, stamp, cmd := startedLongLived(t)
	own := windows.GetCurrentProcessId()
	ownStamp, err := processStamp(windows.CurrentProcess(), own)
	if err != nil {
		t.Fatal(err)
	}
	writeStopMarker(t, state, fmt.Sprintf("%d %d\n", pid, stamp))
	if !h.stopRequested() {
		t.Fatal("a marker of a live installer was ignored")
	}
	for name, body := range map[string]string{
		"empty":                 "",
		"garbage":               "stop",
		"the id of another run": fmt.Sprintf("%d %d\n", pid, stamp+1),
		"an id nobody has":      fmt.Sprintf("%d %d\n", own, ownStamp+1),
	} {
		writeStopMarker(t, state, body)
		if h.stopRequested() {
			t.Errorf("a marker that is %s stopped the keeper", name)
		}
	}
	writeStopMarker(t, state, fmt.Sprintf("%d %d\n", pid, stamp))
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if h.stopRequested() {
		t.Fatal("a marker whose installer died stopped the keeper")
	}
}

func TestWindowsKeeperKeepsRunningAfterAnInstallerDiedLeavingItsStopMarker(t *testing.T) {
	state := windowsUserState(t)
	stub := windowsProgram(t, state, "stub.exe")
	pid, stamp, cmd := startedLongLived(t)
	keeper := startKeeperChild(t, state, stub)
	node := waitKeeperPID(t, state, 0)
	writeStopMarker(t, state, fmt.Sprintf("%d %d\n", pid, stamp))
	eventuallyWithin(t, 20*time.Second, "the keeper to see the live installer", func() bool {
		if !processAlive(pid, stamp) {
			t.Fatal("the stand-in installer ended by itself, so its marker no longer counts")
		}
		return processGone(node)
	})
	_ = waitExit(t, keeper)
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if keeperRuns(t, keeperHost{state: state}) {
		t.Fatal("the keeper did not stop for a live installer")
	}
	startKeeperChild(t, state, stub)
	second := waitKeeperPID(t, state, node)
	if processGone(second) {
		t.Fatal("the node did not start")
	}
	time.Sleep(500 * time.Millisecond)
	if processGone(second) || !keeperRuns(t, keeperHost{state: state}) {
		t.Fatal("a keeper that starts beside the marker of a dead installer exited")
	}
}

func TestWindowsKeeperStopReplacesAMarkerLeftByADeadInstaller(t *testing.T) {
	state := windowsUserState(t)
	held, err := state.policy().Lock(state.Path, keeperLockName)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	writeStopMarker(t, state, "1 1\n")
	if _, err := lockKeeper(keeperHost{state: state, wait: 200 * time.Millisecond}); !errors.Is(err, errKeeperStillRunning) {
		t.Fatalf("stopping beside a stale marker: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(state.Path, keeperStopName)); err == nil {
		t.Fatal("a stale marker was left behind")
	}
}
