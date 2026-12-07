//go:build unix

package cliworker

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

type sweepRig struct {
	state       string
	work        string
	groupExists func(int) bool
}

func newSweepRig(t *testing.T) *sweepRig {
	t.Helper()
	r := &sweepRig{state: t.TempDir(), work: t.TempDir()}
	first, err := New(Config{Node: &NodeMode{StateDir: r.state, WorkDir: r.work}})
	if err != nil {
		t.Fatal(err)
	}
	first.Close()
	return r
}

func (r *sweepRig) records() string { return filepath.Join(r.state, "cli", ".worker") }

func (r *sweepRig) start() (*Worker, error) {
	return New(Config{Node: &NodeMode{StateDir: r.state, WorkDir: r.work}, groupExists: r.groupExists})
}

func (r *sweepRig) plant(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(r.records(), name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func recordFor(t *testing.T, boot string, pid int) string {
	t.Helper()
	start, err := startTime(pid)
	if err != nil {
		t.Fatal(err)
	}
	if boot == "" {
		boot = "-"
	}
	return fmt.Sprintf("%s %d %s\n", boot, pid, start)
}

func inOwnGroup(t *testing.T, script string) (*exec.Cmd, io.WriteCloser) {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
	return cmd, stdin
}

func exited(cmd *exec.Cmd) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	return done
}

func TestAStartKillsTheGroupOfARecordedLeader(t *testing.T) {
	r := newSweepRig(t)
	cmd, _ := inOwnGroup(t, "sleep 300")
	gone := exited(cmd)
	rec := r.plant(t, "turn-old-1.pid", recordFor(t, bootID(), cmd.Process.Pid))
	w, err := r.start()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	select {
	case <-gone:
	case <-time.After(5 * time.Second):
		t.Fatal("the leader of a recorded group was left running")
	}
	if _, err := os.Lstat(rec); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the record stayed: %v", err)
	}
}

func TestAStartKillsWhatSurvivesItsLeader(t *testing.T) {
	r := newSweepRig(t)
	cmd, release := inOwnGroup(t, "sleep 300 & read line; exit 0")
	pgid := cmd.Process.Pid
	rec := r.plant(t, "turn-orphan-1.pid", recordFor(t, bootID(), pgid))
	_ = release.Close()
	_ = cmd.Wait()
	if !groupExists(pgid) {
		t.Fatal("the fixture's child did not outlive its leader")
	}
	if _, err := startTime(pgid); err == nil {
		t.Fatal("the fixture's leader is still there")
	}
	w, err := r.start()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if groupExists(pgid) {
		t.Fatal("a child of a recorded group outlived its leader and the sweep")
	}
	if _, err := os.Lstat(rec); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the record stayed: %v", err)
	}
}

func TestAStartLeavesAStrangerWithTheNumberOfARecordedLeader(t *testing.T) {
	r := newSweepRig(t)
	cmd, _ := inOwnGroup(t, "sleep 300")
	gone := exited(cmd)
	rec := r.plant(t, "turn-old-1.pid", fmt.Sprintf("- %d a-start-time-it-never-had\n", cmd.Process.Pid))
	w, err := r.start()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	select {
	case <-gone:
		t.Fatal("a process whose start time differs from the record was killed")
	case <-time.After(500 * time.Millisecond):
	}
	if _, err := os.Lstat(rec); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the stale record stayed: %v", err)
	}
}

func TestARecordOfAnotherBootNamesNoOne(t *testing.T) {
	cmd, _ := inOwnGroup(t, "sleep 300")
	rec := filepath.Join(t.TempDir(), "turn-old-1.pid")
	if err := os.WriteFile(rec, []byte(recordFor(t, "boot-a", cmd.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	if pgid, _ := readNodeRecord(rec, "boot-a"); pgid != cmd.Process.Pid {
		t.Fatalf("a record of this boot named group %d, want %d", pgid, cmd.Process.Pid)
	}
	if pgid, _ := readNodeRecord(rec, "boot-b"); pgid != 0 {
		t.Fatalf("a record of another boot named group %d", pgid)
	}
	if pgid, _ := readNodeRecord(rec, ""); pgid != cmd.Process.Pid {
		t.Fatalf("with no boot id to compare the record named group %d", pgid)
	}
}

func TestAStartReadsOnlyBoundedRegularRecords(t *testing.T) {
	r := newSweepRig(t)
	fifo := filepath.Join(r.records(), "turn-fifo-1.pid")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	big := r.plant(t, "turn-big-1.pid", "- 1 "+strings.Repeat("x", 400))
	bad := r.plant(t, "turn-bad-1.pid", "not a record")
	link := filepath.Join(r.records(), "turn-link-1.pid")
	if err := os.Symlink("/etc/hosts", link); err != nil {
		t.Fatal(err)
	}
	temp := r.plant(t, ".new-123", "half")
	started := make(chan error, 1)
	go func() {
		w, err := r.start()
		if err == nil {
			w.Close()
		}
		started <- err
	}()
	select {
	case err := <-started:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the sweep blocked on a record that is not a regular file")
	}
	for _, p := range []string{fifo, big, bad, link, temp} {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s stayed: %v", filepath.Base(p), err)
		}
	}
}

func TestAStartRefusesToServeWhileAGroupOfAnEarlierRunIsNotConfirmedGone(t *testing.T) {
	r := newSweepRig(t)
	cmd, _ := inOwnGroup(t, "sleep 300")
	_ = exited(cmd)
	rec := r.plant(t, "turn-old-1.pid", recordFor(t, bootID(), cmd.Process.Pid))
	defer SetRecordWaitForTest(200 * time.Millisecond)()
	r.groupExists = func(int) bool { return true }
	if w, err := r.start(); err == nil {
		w.Close()
		t.Fatal("a worker started with a group of an earlier run still there")
	}
	if _, err := os.Lstat(rec); err != nil {
		t.Fatalf("the record of a group that was not confirmed gone was removed: %v", err)
	}
}

func TestAStartRefusesARecordOfAnyLengthThatItCouldNotBoundTheReadOf(t *testing.T) {
	r := newSweepRig(t)
	cmd, _ := inOwnGroup(t, "sleep 300")
	gone := exited(cmd)
	padded := recordFor(t, bootID(), cmd.Process.Pid) + strings.Repeat(" ", 1<<20)
	rec := r.plant(t, "turn-padded-1.pid", padded)
	w, err := r.start()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	select {
	case <-gone:
		t.Fatal("a record far over the size of a record was acted on")
	case <-time.After(500 * time.Millisecond):
	}
	if _, err := os.Lstat(rec); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the oversized record stayed: %v", err)
	}
}

func TestAStartThatCannotReadARecordDoesNotServeAndKeepsIt(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a root process reads any file")
	}
	r := newSweepRig(t)
	cmd, _ := inOwnGroup(t, "sleep 300")
	gone := exited(cmd)
	rec := r.plant(t, "turn-hidden-1.pid", recordFor(t, bootID(), cmd.Process.Pid))
	if err := os.Chmod(rec, 0); err != nil {
		t.Fatal(err)
	}
	if w, err := r.start(); err == nil {
		w.Close()
		t.Fatal("a worker started with a record it could not read")
	}
	if _, err := os.Lstat(rec); err != nil {
		t.Fatalf("the record of a group that was not examined was removed: %v", err)
	}
	if err := os.Chmod(rec, 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := r.start()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	select {
	case <-gone:
	case <-time.After(5 * time.Second):
		t.Fatal("the group was not stopped once its record could be read")
	}
}

type endlessSpaces struct{ read int }

func (e *endlessSpaces) Read(b []byte) (int, error) {
	if e.read >= 4096 {
		return 0, io.EOF
	}
	n := min(len(b), 4096-e.read)
	for i := range b[:n] {
		b[i] = ' '
	}
	e.read += n
	return n, nil
}

func TestARecordIsReadOnlyUpToItsBound(t *testing.T) {
	src := &endlessSpaces{}
	if pgid, err := parseNodeRecord(src, bootID()); pgid != 0 || err != nil {
		t.Fatalf("pgid %d, err %v", pgid, err)
	}
	if src.read > maxRecordBytes+1 {
		t.Fatalf("read %d bytes of a record that may have %d", src.read, maxRecordBytes)
	}
}
