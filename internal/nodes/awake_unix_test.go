//go:build linux || darwin

package nodes

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func fakeInhibitor(t *testing.T) (command func() awakeCommand, pidFile string) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "a")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	pidFile = filepath.Join(dir, "pid")
	script := filepath.Join(dir, "inhibit")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho $$ > \""+pidFile+"\"\nexec sleep 300\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return func() awakeCommand { return awakeCommand{path: script, attr: &syscall.SysProcAttr{Setpgid: true}} }, pidFile
}

func readPID(t *testing.T, file string) int {
	t.Helper()
	var pid int
	eventually(t, "the inhibitor to start", func() bool {
		data, err := os.ReadFile(file)
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(data)))
		return err == nil
	})
	return pid
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func TestTheComputerIsHeldAwakeOnlyWhileATurnRunsAndLetGoWhenTheLastEnds(t *testing.T) {
	command, pidFile := fakeInhibitor(t)
	a := newAwakeWith(true, func(exited func(time.Duration)) (func(), error) {
		return startAwakeProcess(command(), exited)
	}, nil)
	first := a.Hold()
	pid := readPID(t, pidFile)
	if !alive(pid) {
		t.Fatal("the inhibitor is not running during a turn")
	}
	second := a.Hold()
	first()
	first()
	if !alive(pid) {
		t.Fatal("one turn ending let go while another still runs")
	}
	second()
	eventually(t, "the inhibitor to end with the last turn", func() bool { return !alive(pid) })
	if a.Unavailable() {
		t.Fatal("a deliberate release was taken for a refusal")
	}
	if err := os.Remove(pidFile); err != nil {
		t.Fatal(err)
	}
	third := a.Hold()
	defer third()
	if second := readPID(t, pidFile); second == pid || !alive(second) {
		t.Fatalf("a later turn did not hold the computer again: %d then %d", pid, second)
	}
}

func TestNothingIsHeldWhenKeepAwakeIsOffOrNobodyAsks(t *testing.T) {
	var started atomic.Int32
	start := func(func(time.Duration)) (func(), error) {
		started.Add(1)
		return func() {}, nil
	}
	newAwakeWith(false, start, nil).Hold()()
	var none *Awake
	none.Hold()()
	if none.Unavailable() || started.Load() != 0 {
		t.Fatalf("%d holds were started", started.Load())
	}
	on := newAwakeWith(true, start, nil)
	if started.Load() != 0 {
		t.Fatal("holding began before a turn ran")
	}
	on.Hold()()
	if started.Load() != 1 {
		t.Fatalf("one turn made %d holds", started.Load())
	}
}

func TestAnInhibitorTheSystemRefusesIsReportedOnceAndNeverBlocksATurn(t *testing.T) {
	var reports []string
	var tries atomic.Int32
	a := newAwakeWith(true, func(exited func(time.Duration)) (func(), error) {
		tries.Add(1)
		go exited(20 * time.Millisecond)
		return func() {}, nil
	}, func(message string) { reports = append(reports, message) })
	release := a.Hold()
	eventually(t, "the refusal to be noticed", a.Unavailable)
	release()
	a.Hold()()
	eventually(t, "the second refusal", func() bool { return tries.Load() == 2 })
	if len(reports) != 1 || !strings.Contains(reports[0], "keep-awake unavailable") {
		t.Fatalf("reports: %q", reports)
	}
}

func TestAnInhibitorThatEndsAfterRunningIsStartedAgainWhileATurnRuns(t *testing.T) {
	var tries atomic.Int32
	a := newAwakeWith(true, func(exited func(time.Duration)) (func(), error) {
		if tries.Add(1) == 1 {
			go exited(5 * time.Second)
		}
		return func() {}, nil
	}, nil)
	defer a.Hold()()
	eventually(t, "the hold to start again", func() bool { return tries.Load() == 2 })
	if a.Unavailable() {
		t.Fatal("an inhibitor that had run was taken for a refusal")
	}
}
