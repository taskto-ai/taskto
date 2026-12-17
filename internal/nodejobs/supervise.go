package nodejobs

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
)

const (
	exitBadSpec  = 2
	exitNoLock   = 3
	exitNoOutput = 4
	exitNoState  = 5
	exitNoEnd    = 6
	exitClaimed  = 7
	exitRefused  = 8
)

type process interface {
	Wait() (code int, known bool)
	Terminate()
	Kill()
	Cleanup()
}

func claim(dir string) bool {
	f, err := os.OpenFile(filepath.Join(dir, claimName), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

func claimed(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, claimName))
	return err == nil
}

func Supervise(dir string, hold func() func()) int {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	spec, err := readSpec(dir)
	if err != nil || spec.ID != filepath.Base(dir) || !ValidID(spec.ID) {
		return exitBadSpec
	}
	if err := harden(); err != nil {
		return exitRefused
	}
	release, err := holdLock(filepath.Join(dir, lockName))
	if err != nil {
		return exitNoLock
	}
	defer release()
	if !claim(dir) {
		return exitClaimed
	}
	if _, err := readState(dir); err == nil || !errors.Is(err, os.ErrNotExist) {
		return exitClaimed
	}
	signal.Ignore(syscall.SIGHUP)
	stops := make(chan os.Signal, 1)
	signal.Notify(stops, os.Interrupt, syscall.SIGTERM)
	out, err := openOutput(dir, spec.Keep)
	if err != nil {
		return exitNoOutput
	}
	awake := func() {}
	if spec.KeepAwake && hold != nil {
		awake = sync.OnceFunc(hold())
	}
	defer awake()
	state := State{Status: Running, PID: os.Getpid(), Started: time.Now().UnixMilli(), Cgroup: ownCgroup(spec.ID)}
	if err := writeState(dir, state); err != nil {
		_ = out.Close()
		return exitNoState
	}
	ready := func(m Mark) error {
		state.Group, state.GroupStart = m.Group, m.Start
		return writeState(dir, state)
	}
	status, code, known := run(dir, spec, out, stops, ready, awake)
	state.Status, state.Ended, state.Truncated = status, time.Now().UnixMilli(), out.Truncated()
	if known {
		state.Exit = &code
	}
	_ = out.Close()
	if decided, err := readState(dir); err == nil && decided.Status.Over() {
		return 0
	}
	if err := writeState(dir, state); err != nil {
		return exitNoEnd
	}
	return 0
}

func run(dir string, spec Spec, out io.Writer, stops <-chan os.Signal, ready func(Mark) error, awake func()) (Status, int, bool) {
	proc, err := startCommand(spec, out, ready)
	if err != nil {
		_, _ = fmt.Fprintln(out, "taskto could not start the command")
		return Exited, 127, true
	}
	finished := make(chan struct{})
	var code int
	var known bool
	go func() {
		code, known = proc.Wait()
		close(finished)
	}()
	deadline := time.NewTimer(time.Until(time.UnixMilli(spec.Deadline)))
	defer deadline.Stop()
	poll := time.NewTicker(100 * time.Millisecond)
	defer poll.Stop()
	status := Exited
	for ended := false; !ended; {
		select {
		case <-finished:
			ended = true
		case <-deadline.C:
			status = TimedOut
			ended = true
		case <-stops:
			status = Lost
			ended = true
		case <-poll.C:
			if _, err := os.Lstat(filepath.Join(dir, stopName)); err == nil {
				status = Stopped
				ended = true
			}
		}
	}
	if status != Exited {
		end(proc, finished)
		awake()
		proc.Cleanup()
		return status, 0, false
	}
	awake()
	proc.Cleanup()
	return Exited, code, known
}

func end(proc process, finished <-chan struct{}) {
	proc.Terminate()
	select {
	case <-finished:
		return
	case <-time.After(killGrace):
	}
	proc.Kill()
	select {
	case <-finished:
	case <-time.After(killGrace):
	}
}
