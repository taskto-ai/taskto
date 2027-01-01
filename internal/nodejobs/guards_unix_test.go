//go:build unix

package nodejobs

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func program(t *testing.T, mode, path string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return "'" + exe + "' " + mode + " '" + path + "'"
}

func prepare(t *testing.T, command string) (string, Spec) {
	t.Helper()
	req := request(t, command, time.Hour)
	spec := Spec{ID: req.ID, User: req.User, Conversation: req.Conversation, Command: req.Command, Dir: req.Dir, Env: DefaultEnv(), Deadline: req.Deadline, Keep: OutputCap}
	dir := filepath.Join(t.TempDir(), spec.ID)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(filepath.Join(dir, specName), spec); err != nil {
		t.Fatal(err)
	}
	return dir, spec
}

func lines(path string) int {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	return strings.Count(string(raw), "\n")
}

func lateEngine(t *testing.T, root string) *Engine {
	t.Helper()
	exe, _ := os.Executable()
	late := time.Now().Add(time.Hour)
	e, err := New(Config{Root: root, Exe: exe, Env: DefaultEnv(), Now: func() time.Time { return late }})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestStoppingAJobEndsADescendantThatLeftItsSession(t *testing.T) {
	e := newEngine(t, t.TempDir())
	marker := filepath.Join(t.TempDir(), "pid")
	req := request(t, program(t, "escapee", marker), time.Hour)
	if _, err := e.Start(req); err != nil {
		t.Fatal(err)
	}
	pid := readPID(t, marker)
	if _, err := e.Stop(req.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the escaped process to be gone", func() bool { return !alive(pid) })
}

func TestAJobThatEndsOnItsOwnLeavesNoBackgroundProcess(t *testing.T) {
	e := newEngine(t, t.TempDir())
	marker := filepath.Join(t.TempDir(), "pid")
	req := request(t, program(t, "sleeper", marker)+" &", time.Hour)
	if _, err := e.Start(req); err != nil {
		t.Fatal(err)
	}
	pid := readPID(t, marker)
	eventually(t, "the end", func() bool { return statusOf(t, e, req.ID) == Exited })
	eventually(t, "the background process to be gone", func() bool { return !alive(pid) })
}

func TestAKilledSupervisorTakesTheJobsProcessesWithItWhenTheEngineLooksAgain(t *testing.T) {
	root := t.TempDir()
	e := newEngine(t, root)
	marker := filepath.Join(t.TempDir(), "pid")
	req := request(t, program(t, "sleeper", marker)+" & wait", time.Hour)
	if _, err := e.Start(req); err != nil {
		t.Fatal(err)
	}
	pid := readPID(t, marker)
	state, err := readState(filepath.Join(root, req.ID))
	if err != nil || state.Group <= 1 || state.GroupStart == "" {
		t.Fatalf("the state does not name the process group: %+v, %v", state, err)
	}
	if err := syscall.Kill(state.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a lost job", func() bool { return statusOf(t, e, req.ID) == Lost })
	eventually(t, "the process to be gone", func() bool { return !alive(pid) })
}

func gone(cmd *exec.Cmd) bool {
	var status syscall.WaitStatus
	pid, _ := syscall.Wait4(cmd.Process.Pid, &status, syscall.WNOHANG, nil)
	return pid == cmd.Process.Pid
}

func TestAProcessGroupThatIsNotTheJobsIsLeftAlone(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "pid")
	exe, _ := os.Executable()
	cmd := exec.Command(exe, "sleeper", marker)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	readPID(t, marker)
	reap(newID(), State{Status: Running, Group: cmd.Process.Pid, GroupStart: "not when it started"})
	time.Sleep(200 * time.Millisecond)
	if gone(cmd) {
		t.Fatal("a process group with another start time was killed")
	}
	reap(newID(), State{Status: Running, Group: cmd.Process.Pid, GroupStart: processStart(cmd.Process.Pid)})
	eventually(t, "the matching group to be killed", func() bool { return gone(cmd) })
}

func TestASecondSupervisorForTheSameJobRunsNothing(t *testing.T) {
	e := newEngine(t, t.TempDir())
	proof := filepath.Join(t.TempDir(), "ran")
	req := request(t, "echo ran >> '"+proof+"'", time.Hour)
	if _, err := e.Start(req); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the end", func() bool { return statusOf(t, e, req.ID) == Exited })
	dir := e.dir(req.ID)
	eventually(t, "the supervisor to be gone", func() bool { return !lockHeld(filepath.Join(dir, lockName)) })
	before, _ := readState(dir)
	if code := Supervise(dir, nil); code != exitClaimed {
		t.Fatalf("a second supervisor exited with %d", code)
	}
	after, err := readState(dir)
	if err != nil || after.Status != Exited || after.Ended != before.Ended || lines(proof) != 1 {
		t.Fatalf("state %+v then %+v, %v, the command ran %d times", before, after, err, lines(proof))
	}
}

func TestASupervisorLeavesADecidedJobAlone(t *testing.T) {
	proof := filepath.Join(t.TempDir(), "ran")
	dir, _ := prepare(t, "echo ran >> '"+proof+"'")
	lost := State{Status: Lost, Started: time.Now().UnixMilli(), Ended: time.Now().UnixMilli()}
	if err := writeState(dir, lost); err != nil {
		t.Fatal(err)
	}
	if code := Supervise(dir, nil); code != exitClaimed {
		t.Fatalf("the supervisor exited with %d", code)
	}
	state, err := readState(dir)
	if err != nil || state != lost || lines(proof) != 0 {
		t.Fatalf("state %+v, %v, the command ran %d times", state, err, lines(proof))
	}
}

type slowLaunch struct {
	cmd    *exec.Cmd
	exited <-chan struct{}
}

func (s slowLaunch) over() bool {
	select {
	case <-s.exited:
		return true
	default:
		return false
	}
}

func (s slowLaunch) killed() bool {
	status, ok := s.cmd.ProcessState.Sys().(syscall.WaitStatus)
	return ok && status.Signaled() && status.Signal() == syscall.SIGKILL
}

func TestASlowFirstLaunchDoesNotRunTheCommandTwice(t *testing.T) {
	const firstWait, secondWait, watchdogWait = 2 * time.Second, time.Minute, 30 * time.Second
	work := t.TempDir()
	pidFile := filepath.Join(work, "slow.pid")
	wake := filepath.Join(work, "wake")
	proof := filepath.Join(work, "ran")
	slow := filepath.Join(work, "slow")
	script := "#!/bin/sh\necho $$ > '" + pidFile + "'\nwhile [ ! -e '" + wake + "' ]; do kill -0 $PPID || exit 1; sleep 0.1; done\nwhile [ \"$1\" != \"--\" ]; do shift; done\nshift\nexec \"$@\"\n"
	if err := os.WriteFile(slow, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	var e *Engine
	var first slowLaunch
	var watchdog *time.Timer
	launches := 0
	launcher := func(exe string, args, env []string) (*exec.Cmd, <-chan struct{}, error) {
		launches++
		if launches > 1 {
			e.cfg.StartWait = secondWait
			return launch(exe, args, env)
		}
		cmd, exited, err := launch(exe, args, env)
		if err != nil {
			return nil, nil, err
		}
		first = slowLaunch{cmd: cmd, exited: exited}
		t.Cleanup(func() { _ = cmd.Process.Kill(); <-exited })
		readPID(t, pidFile)
		watchdog = time.AfterFunc(watchdogWait, func() { _ = cmd.Process.Kill() })
		return cmd, exited, nil
	}
	exe, _ := os.Executable()
	e, err := New(Config{Root: t.TempDir(), Exe: exe, Env: DefaultEnv(), Scope: slow, StartWait: firstWait, Launch: launcher})
	if err != nil {
		t.Fatal(err)
	}
	req := request(t, "echo ran >> '"+proof+"'", time.Hour)
	if _, err := e.Start(req); err != nil {
		t.Fatal(err)
	}
	if !watchdog.Stop() {
		t.Fatal("the start waited for the first launch")
	}
	if !first.over() {
		t.Error("the first launch was left running")
	}
	eventually(t, "the end", func() bool { return statusOf(t, e, req.ID) == Exited })
	eventually(t, "the supervisor to be gone", func() bool { return !lockHeld(filepath.Join(e.dir(req.ID), lockName)) })
	if err := os.WriteFile(wake, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the first launch to be over", first.over)
	if !first.killed() {
		t.Errorf("the first launch was not stopped, it ended with %v", first.cmd.ProcessState)
	}
	if n := lines(proof); n != 1 || launches != 2 || statusOf(t, e, req.ID) != Exited {
		t.Fatalf("the command ran %d times in %d launches, status %q", n, launches, statusOf(t, e, req.ID))
	}
}

func TestAJobWhoseSupervisorNeverClaimedIsLostAndNeverRunsLater(t *testing.T) {
	root := t.TempDir()
	e := lateEngine(t, root)
	proof := filepath.Join(t.TempDir(), "ran")
	dir, spec := prepare(t, "echo ran >> '"+proof+"'")
	moved := filepath.Join(root, spec.ID)
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	if got := statusOf(t, e, spec.ID); got != Lost {
		t.Fatalf("an unstarted job is %q", got)
	}
	if !claimed(moved) {
		t.Fatal("marking a job lost left it open to a late supervisor")
	}
	if code := Supervise(moved, nil); code != exitClaimed || lines(proof) != 0 {
		t.Fatalf("a late supervisor exited with %d and the command ran %d times", code, lines(proof))
	}
}

func TestAJobWhoseSupervisorClaimedAndIsAliveIsNotLost(t *testing.T) {
	root := t.TempDir()
	e := lateEngine(t, root)
	dir, spec := prepare(t, "true")
	moved := filepath.Join(root, spec.ID)
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	if !claim(moved) {
		t.Fatal("no claim")
	}
	release, err := holdLock(filepath.Join(moved, lockName))
	if err != nil {
		t.Fatal(err)
	}
	if got := statusOf(t, e, spec.ID); got != Running {
		t.Fatalf("a job whose supervisor is starting is %q", got)
	}
	release()
	if got := statusOf(t, e, spec.ID); got != Lost {
		t.Fatalf("a claimed job whose supervisor is gone is %q", got)
	}
}

func TestTheSupervisorHoldsTheComputerAwakeForTheJobOnly(t *testing.T) {
	work := t.TempDir()
	held := filepath.Join(work, "hold")
	exe, _ := os.Executable()
	e, err := New(Config{Root: t.TempDir(), Exe: exe, Env: append(DefaultEnv(), "TASKTO_TEST_HOLD="+held), KeepAwake: true})
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(work, "pid")
	req := request(t, program(t, "sleeper", marker), time.Hour)
	if _, err := e.Start(req); err != nil {
		t.Fatal(err)
	}
	readPID(t, marker)
	if _, err := os.Stat(held + ".held"); err != nil {
		t.Fatalf("the supervisor holds nothing: %v", err)
	}
	if _, err := os.Stat(held + ".released"); err == nil {
		t.Fatal("the hold was released while the job runs")
	}
	if _, err := e.Stop(req.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the hold to be released", func() bool { _, err := os.Stat(held + ".released"); return err == nil })
}

func TestAJobThatIsNotToKeepTheComputerAwakeHoldsNothing(t *testing.T) {
	work := t.TempDir()
	held := filepath.Join(work, "hold")
	exe, _ := os.Executable()
	e, err := New(Config{Root: t.TempDir(), Exe: exe, Env: append(DefaultEnv(), "TASKTO_TEST_HOLD="+held)})
	if err != nil {
		t.Fatal(err)
	}
	req := request(t, "true", time.Hour)
	if _, err := e.Start(req); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the end", func() bool { return statusOf(t, e, req.ID) == Exited })
	if _, err := os.Stat(held + ".held"); err == nil {
		t.Fatal("a job that does not keep the computer awake took a hold")
	}
}

func TestRootIsRefused(t *testing.T) {
	for _, ids := range [][2]int{{0, 0}, {1000, 0}, {0, 1000}} {
		if err := refuseRoot(ids[0], ids[1]); err == nil {
			t.Errorf("uid %d euid %d was allowed", ids[0], ids[1])
		}
	}
	if err := refuseRoot(1000, 1000); err != nil {
		t.Errorf("an ordinary user was refused: %v", err)
	}
}

func TestASupervisorDoesNotRunAJobAnotherSupervisorClaimed(t *testing.T) {
	proof := filepath.Join(t.TempDir(), "ran")
	dir, _ := prepare(t, "echo ran >> '"+proof+"'")
	if !claim(dir) {
		t.Fatal("no claim")
	}
	if code := Supervise(dir, nil); code != exitClaimed || lines(proof) != 0 {
		t.Fatalf("the supervisor exited with %d and the command ran %d times", code, lines(proof))
	}
	if _, err := readState(dir); err == nil {
		t.Fatal("the second supervisor wrote a state")
	}
}

func TestAFirstLaunchThatClaimedTheJobIsNeverFollowedByASecond(t *testing.T) {
	work := t.TempDir()
	proof := filepath.Join(work, "ran")
	claiming := filepath.Join(work, "claiming")
	script := "#!/bin/sh\nfor last; do :; done\n: > \"$last/claim\"\nexit 1\n"
	if err := os.WriteFile(claiming, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	exe, _ := os.Executable()
	root := t.TempDir()
	e, err := New(Config{Root: root, Exe: exe, Env: DefaultEnv(), Scope: claiming})
	if err != nil {
		t.Fatal(err)
	}
	req := request(t, "echo ran >> '"+proof+"'", time.Hour)
	if _, err := e.Start(req); !errors.Is(err, ErrStart) {
		t.Fatalf("a start whose first launch claimed the job: %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	if lines(proof) != 0 {
		t.Fatal("the command ran after a claimed first launch")
	}
	if _, err := os.Stat(filepath.Join(root, req.ID)); err != nil {
		t.Fatalf("the job's folder was removed: %v", err)
	}
}

func TestStrayProcessesThatAreAlreadyDeadAreNotTargets(t *testing.T) {
	now := []entry{
		{pid: 10, ppid: 1, start: "a"},
		{pid: 11, ppid: 10, start: "b"},
		{pid: 12, ppid: 10, zombie: true, start: "c"},
		{pid: 13, ppid: 99, start: "d"},
	}
	seen := map[int]string{}
	got := collectTree(10, now, seen)
	if len(got) != 1 || got[0] != 11 {
		t.Fatalf("targets %v", got)
	}
	if seen[13] != "" {
		t.Fatalf("a process outside the tree was remembered: %v", seen)
	}
}

func TestAProcessThatTookAKilledDescendantsNumberIsNotKilled(t *testing.T) {
	seen := map[int]string{20: "old start"}
	now := []entry{{pid: 20, ppid: 1, start: "new start"}}
	if got := collectTree(10, now, seen); len(got) != 0 {
		t.Fatalf("targets %v", got)
	}
	now[0].start = "old start"
	if got := collectTree(10, now, seen); len(got) != 1 || got[0] != 20 {
		t.Fatalf("targets %v", got)
	}
}

func TestAFirstLaunchThatCannotBeStoppedIsNotFollowedBySecond(t *testing.T) {
	var launches atomic.Int32
	exe, _ := os.Executable()
	e, err := New(Config{Root: t.TempDir(), Exe: exe, Env: DefaultEnv(), Scope: "/bin/sh", StartWait: 100 * time.Millisecond, Launch: func(string, []string, []string) (*exec.Cmd, <-chan struct{}, error) {
		launches.Add(1)
		return nil, make(chan struct{}), nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	req := request(t, "echo ran", time.Hour)
	if _, err := e.Start(req); !errors.Is(err, ErrStart) {
		t.Fatalf("a start whose first launch never ended: %v", err)
	}
	if launches.Load() != 1 {
		t.Fatalf("%d launches", launches.Load())
	}
	if _, err := e.Get(req.ID, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the job that did not start is %v", err)
	}
}
