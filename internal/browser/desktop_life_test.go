//go:build unix

package browser

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

type gatedChild struct {
	cmd  *exec.Cmd
	life *os.File
	done chan struct{}
}

func startGated(t *testing.T, devtools []*os.File, argv ...string) *gatedChild {
	t.Helper()
	gateR, gateW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	lifeR, lifeW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	shell := gatedCommand(3+len(devtools), 4+len(devtools), nil, argv)
	cmd := exec.Command(shell[0], shell[1:]...)
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	cmd.ExtraFiles = append(append([]*os.File(nil), devtools...), gateR, lifeR)
	NewSession(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	gateR.Close()
	lifeR.Close()
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		lifeW.Close()
		gateW.Close()
	})
	if _, err := gateW.Write([]byte("\n")); err != nil {
		t.Fatal(err)
	}
	gateW.Close()
	time.Sleep(300 * time.Millisecond)
	return &gatedChild{cmd: cmd, life: lifeW, done: done}
}

func TestTheLifetimeWatcherHoldsNoDevToolsDescriptor(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	r2, w2, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer r2.Close()
	child := startGated(t, []*os.File{w, w2}, "/bin/sleep", "30")
	w.Close()
	w2.Close()
	if err := syscall.Kill(child.cmd.Process.Pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	<-child.done
	for _, end := range []*os.File{r, r2} {
		got := make(chan struct{})
		go func() {
			_, _ = end.Read(make([]byte, 1))
			close(got)
		}()
		select {
		case <-got:
		case <-time.After(3 * time.Second):
			t.Fatal("a DevTools pipe never ended: the watcher holds a copy of its other end")
		}
	}
}

func TestTheLifetimeWatcherSurvivesTheGroupsTerm(t *testing.T) {
	child := startGated(t, nil, "/bin/sh", "-c", "trap '' TERM; while :; do sleep 1; done")
	if err := syscall.Kill(-child.cmd.Process.Pid, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-child.done:
		t.Fatal("the program meant to ignore TERM ended")
	case <-time.After(400 * time.Millisecond):
	}
	child.life.Close()
	select {
	case <-child.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the node's end of the lifetime pipe closed after a TERM and the group stayed")
	}
}

func TestAStopDoesNotWaitOutTheGraceForTheWatcherOnceTheLeaderHasExited(t *testing.T) {
	_, m := filteredFixture(t)
	if err := m.Start(context.Background(), acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	if err := m.Stop(context.Background(), acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the session to end", func() bool {
		st, _ := m.Status(context.Background(), acct(1))
		return !st[Personal].Running
	})
	if took := time.Since(began); took > 700*time.Millisecond {
		t.Fatalf("a stop took %v: it waited out the grace for a process that ignores TERM", took)
	}
}

func TestTheLifetimeWatcherIgnoresTermFromTheMomentItIsForked(t *testing.T) {
	setSeam(t, &watcherLag, "sleep 2; ")
	child := startGated(t, nil, "/bin/sh", "-c", "trap '' TERM; while :; do sleep 1; done")
	if err := syscall.Kill(-child.cmd.Process.Pid, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	child.life.Close()
	select {
	case <-child.done:
	case <-time.After(8 * time.Second):
		t.Fatal("a TERM that came before the watcher was set up ended it, and the group stayed")
	}
}

func TestAHelperThatIgnoresTermEndsWithTheNodeAfterItsLeaderIsGone(t *testing.T) {
	h, m := procHost(t)
	root := DesktopPaths(h.State).Root
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "helper"), []byte("trap"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := sendSignal
	setSeam(t, &sendSignal, func(pgid int, sig signal) error {
		if sig == syscall.SIGTERM || sig == syscall.SIGKILL {
			return nil
		}
		return old(pgid, sig)
	})
	t.Cleanup(m.Close)
	if err := m.Start(context.Background(), acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	helper := helperPid(t, h)
	t.Cleanup(func() { _ = syscall.Kill(helper, syscall.SIGKILL) })
	h.mu.Lock()
	fd, err := syscall.Dup(int(h.held[Personal].life.Fd()))
	h.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	nodeEnd := os.NewFile(uintptr(fd), "the node's end of the lifetime pipe")
	t.Cleanup(func() { nodeEnd.Close() })
	leader := readLaunch(t, h, Personal).Pid
	if err := syscall.Kill(leader, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if !waitDead(t, leader) {
		t.Fatal("the leader did not end")
	}
	time.Sleep(300 * time.Millisecond)
	if !pidAlive(helper) {
		t.Fatal("the helper ended before the node did: the test proves nothing")
	}
	nodeEnd.Close()
	if !waitDead(t, helper) {
		t.Fatal("a helper that ignores TERM outlived its node after the browser's main process was gone")
	}
}
