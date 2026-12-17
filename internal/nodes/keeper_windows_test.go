package nodes

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/winproc"
	"taskto.ai/taskto/internal/winsec"
)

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
		args:       []string{"keeper-stub"},
		event:      os.Getenv("TASKTO_KEEPER_EVENT"),
		adopt:      winproc.EndChildrenWithThisProcess,
		first:      10 * time.Millisecond,
		limit:      40 * time.Millisecond,
		healthy:    time.Minute,
	}
	if runKeeper(context.Background(), host) != nil {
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
	if write("canary.txt", os.Getenv("TASKTO_KEEPER_CANARY")) != nil || write("env.txt", strings.Join(os.Environ(), "\n")) != nil || write("node.pid", strconv.Itoa(os.Getpid())) != nil {
		return 4
	}
	time.Sleep(time.Hour)
	return 0
}

func keeperTestEvent() string { return `Local\taskto-test-keeper-` + rand.Text() }

func startKeeperChild(t *testing.T, state *NodeState, program, event string) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "keeper-run")
	cmd.Env = append(os.Environ(), "TASKTO_KEEPER_STATE="+state.Path, "TASKTO_KEEPER_ROOT="+state.root, "TASKTO_KEEPER_PROGRAM="+program, "TASKTO_KEEPER_EVENT="+event, "TASKTO_KEEPER_CANARY=not-for-the-node")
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

func TestWindowsKeeperRestartsAKilledNodeWithAnEmptyEnvironmentAndItsStopEndsTheNode(t *testing.T) {
	state := windowsUserState(t)
	stub := windowsProgram(t, state, "stub.exe")
	event := keeperTestEvent()
	keeper := startKeeperChild(t, state, stub, event)
	first := waitKeeperPID(t, state, 0)
	canary, err := os.ReadFile(filepath.Join(state.Path, "canary.txt"))
	if err != nil || len(canary) != 0 {
		t.Fatalf("the node saw the keeper's environment: %q %v", canary, err)
	}
	env, err := os.ReadFile(filepath.Join(state.Path, "env.txt"))
	if err != nil || strings.Contains(string(env), "TASKTO_KEEPER") || !strings.Contains(strings.ToLower(string(env)), "systemroot=") {
		t.Fatalf("the node's environment: %q %v", env, err)
	}

	second := startKeeperChild(t, state, stub, event)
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

	if err := stopKeeper(keeperHost{state: state, event: event}); err != nil {
		t.Fatal(err)
	}
	if err := waitExit(t, keeper); err != nil {
		t.Fatalf("the stopped keeper: %v", err)
	}
	eventuallyWithin(t, 10*time.Second, "the node to end with its keeper", func() bool { return processGone(next) })
	if err := stopKeeper(keeperHost{state: state, event: event}); err != nil {
		t.Fatalf("stopping a keeper that is not running: %v", err)
	}
}

func TestWindowsKeeperExitEndsTheNodesJob(t *testing.T) {
	state := windowsUserState(t)
	stub := windowsProgram(t, state, "stub.exe")
	keeper := startKeeperChild(t, state, stub, keeperTestEvent())
	pid := waitKeeperPID(t, state, 0)
	if err := keeper.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = keeper.Wait()
	eventuallyWithin(t, 15*time.Second, "the node to end with a killed keeper", func() bool { return processGone(pid) })
}

func TestWindowsKeeperRefusesAnElevatedAccountAndAProgramThatIsNotTheirs(t *testing.T) {
	state := windowsUserState(t)
	refused := errors.New("elevated")
	started := false
	host := keeperHost{state: state, privileges: func() error { return refused }, adopt: func() error { started = true; return nil }, event: keeperTestEvent()}
	if err := runKeeper(t.Context(), host); !errors.Is(err, refused) || started {
		t.Fatalf("an elevated keeper: %v, started %v", err, started)
	}
	host.privileges = func() error { return nil }
	host.program = func() (string, error) { return filepath.Join(state.Path, "missing.cmd"), nil }
	host.args = nil
	host.first, host.limit, host.healthy = time.Millisecond, time.Millisecond, time.Hour
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if err := runKeeper(ctx, host); err != nil {
		t.Fatalf("a keeper that cannot start its node keeps trying and ends with its context: %v", err)
	}
	if _, err := os.Stat(filepath.Join(state.Path, "node.pid")); err == nil {
		t.Fatal("a node was started from a program that is not an .exe")
	}
}
