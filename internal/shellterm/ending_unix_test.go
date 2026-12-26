//go:build linux || darwin

package shellterm

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"
)

func helperOf(t *testing.T, shell int) int {
	t.Helper()
	now, err := processes()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range now {
		if e.pid == shell {
			return e.ppid
		}
	}
	t.Fatal("the shell is gone")
	return 0
}

func startIn(t *testing.T, term *Terminal, mode, after string) int {
	t.Helper()
	path := filepath.Join(realDir(t), mode)
	typeIn(t, term, run(mode, path)+after)
	return pidIn(t, path)
}

func TestEndingATerminalEndsEverythingItStarted(t *testing.T) {
	t.Parallel()
	e := newEngine(t, nil)
	term := openHome(t, e)
	learnShell(t, term)
	background := startIn(t, term, "sleeper", " &")
	ignoring := filepath.Join(realDir(t), "ignoring")
	typeIn(t, term, "(trap '' HUP; "+run("sleeper", ignoring)+") &")
	deaf := pidIn(t, ignoring)
	otherSession := startIn(t, term, "session", "")
	term.End(Closed)
	for name, pid := range map[string]int{"the shell": term.shellForTest(t), "a background job": background, "a program that ignores the hangup": deaf, "a program in a session of its own": otherSession} {
		if alive(pid) {
			t.Errorf("%s still runs after the terminal ended", name)
		}
	}
}

func TestAShellThatExitsLeavesNoBackgroundJob(t *testing.T) {
	t.Parallel()
	e := newEngine(t, nil)
	term := openHome(t, e)
	path := filepath.Join(realDir(t), "job")
	typeIn(t, term, "(trap '' HUP; "+run("sleeper", path)+") &")
	pid := pidIn(t, path)
	typeIn(t, term, "exit")
	<-term.Done()
	if term.Reason() != Exited || alive(pid) {
		t.Fatalf("reason %q, the job runs: %v", term.Reason(), alive(pid))
	}
}

func TestAKilledHelperStillLeavesNothingOfTheShellsSession(t *testing.T) {
	t.Parallel()
	e := newEngine(t, nil)
	term := openHome(t, e)
	learnShell(t, term)
	path := filepath.Join(realDir(t), "job")
	typeIn(t, term, "(trap '' HUP; "+run("sleeper", path)+") &")
	pid := pidIn(t, path)
	if err := syscall.Kill(helperOf(t, term.shellForTest(t)), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	<-term.Done()
	if term.Reason() != Lost {
		t.Fatalf("reason %q", term.Reason())
	}
	if alive(pid) || alive(term.shellForTest(t)) {
		t.Fatal("a program of the terminal's session outlived it")
	}
}

func TestAHelperStoppedFromOutsideIsALostTerminal(t *testing.T) {
	t.Parallel()
	e := newEngine(t, nil)
	term := openHome(t, e)
	learnShell(t, term)
	if err := syscall.Kill(helperOf(t, term.shellForTest(t)), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	<-term.Done()
	if term.Reason() != Lost || alive(term.shellForTest(t)) {
		t.Fatalf("reason %q, the shell runs: %v", term.Reason(), alive(term.shellForTest(t)))
	}
}

func TestAProgramIsToldBeforeItIsKilled(t *testing.T) {
	t.Parallel()
	e := newEngine(t, nil)
	term := openHome(t, e)
	dir := realDir(t)
	told := filepath.Join(dir, "told")
	typeIn(t, term, "(trap 'echo told > "+told+"; exit' HUP; "+run("sleeper", filepath.Join(dir, "pid"))+" & wait) &")
	pidIn(t, filepath.Join(dir, "pid"))
	term.End(Closed)
	if _, err := os.Stat(told); err != nil {
		t.Fatalf("a program that saves its work at a hangup had no chance to: %v", err)
	}
}

func TestAScopeProgramThatHangsDoesNotHoldACancelledOpening(t *testing.T) {
	t.Parallel()
	slow := filepath.Join(realDir(t), "slow")
	if err := os.WriteFile(slow, []byte("#!/bin/sh\nexec sleep 60\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	e := newEngine(t, func(c *Config) { c.Scope = slow })
	folder, err := OpenHome(e.cfg.Account)
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	began := time.Now()
	if _, err := e.Open(ctx, folder, Command{}, testSize); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if took := time.Since(began); took > startWait/2 || e.open != 0 {
		t.Fatalf("it took %v, %d places taken", took, e.open)
	}
}

func TestTheShellEndsWhenTheNodeIsKilled(t *testing.T) {
	t.Parallel()
	dir := realDir(t)
	node := exec.Command(testProgram(), "node", dir)
	if err := node.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = node.Process.Kill() })
	pids := []int{pidIn(t, filepath.Join(dir, "child"))}
	detached := pidIn(t, filepath.Join(dir, "detached"))
	if endsDetached {
		pids = append(pids, detached)
	}
	_ = node.Process.Kill()
	_ = node.Wait()
	for _, pid := range pids {
		eventually(t, "the node's terminal to end", func() bool { return !alive(pid) })
	}
}

func TestANumberGivenToAnotherSessionIsNeverSignalled(t *testing.T) {
	t.Parallel()
	stranger := exec.Command(testProgram(), "sleeper", filepath.Join(t.TempDir(), "pid"))
	stranger.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := stranger.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stranger.Process.Kill(); _ = stranger.Wait() })
	pid := stranger.Process.Pid
	if err := newTree(pid, "another start", 0).kill(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if !alive(pid) {
		t.Fatal("a session that began at another time was ended")
	}
	if err := newTree(pid, startOf(pid), 0).kill(); err != nil || alive(pid) {
		t.Fatalf("the matching session still runs: %v", err)
	}
}

func TestTheTreeNeverHoldsItsOwnProcessOrTheFirstOne(t *testing.T) {
	t.Parallel()
	self := os.Getpid()
	now := []entry{{pid: 1, sid: 1, start: "1"}, {pid: self, ppid: 1, sid: 50, start: "2"}, {pid: 50, ppid: self, sid: 50, start: "3"}, {pid: 51, ppid: 50, sid: 51, start: "4"}, {pid: 52, ppid: 1, sid: 50, start: "5", zombie: true}, {pid: 60, ppid: 1, sid: 60, start: "6"}}
	got := newTree(50, "3", 0).members(now)
	if len(got) != 2 || got[0] != 50 || got[1] != 51 {
		t.Fatalf("members %v", got)
	}
}

func TestAProgramIsToldBeforeTheProgramsItStarted(t *testing.T) {
	t.Parallel()
	newestFirst := []entry{{pid: 40, ppid: 60, sid: 50, start: "5"}, {pid: 70, ppid: 60, sid: 70, start: "4"}, {pid: 60, ppid: 50, sid: 50, start: "3"}, {pid: 50, ppid: 9, sid: 50, start: "2"}, {pid: 9, ppid: 1, sid: 9, start: "1"}}
	got := newTree(50, "2", 9).members(newestFirst)
	if !slices.Equal(got, []int{50, 60, 40, 70}) {
		t.Fatalf("the order is %v, not each program before the ones it started", got)
	}
}

func TestAListingWithALoopOfParentsStillEnds(t *testing.T) {
	t.Parallel()
	got := newTree(50, "1", 0).members([]entry{{pid: 50, ppid: 51, sid: 50, start: "1"}, {pid: 51, ppid: 50, sid: 50, start: "2"}})
	if len(got) != 2 {
		t.Fatalf("members %v", got)
	}
}
