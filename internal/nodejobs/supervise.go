package nodejobs

import (
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

type process interface {
	Wait() (code int, known bool)
	Terminate()
	Kill()
	Cleanup()
}

func Supervise(dir string) int {
	spec, err := readSpec(dir)
	if err != nil || spec.ID != filepath.Base(dir) || !ValidID(spec.ID) {
		return 2
	}
	release, err := holdLock(filepath.Join(dir, lockName))
	if err != nil {
		return 3
	}
	defer release()
	signal.Ignore(syscall.SIGHUP)
	stops := make(chan os.Signal, 1)
	signal.Notify(stops, os.Interrupt, syscall.SIGTERM)
	out, err := openOutput(dir, spec.Keep)
	if err != nil {
		return 4
	}
	state := State{Status: Running, PID: os.Getpid(), Started: time.Now().UnixMilli()}
	if err := writeState(dir, state); err != nil {
		_ = out.Close()
		return 5
	}
	status, code, known := run(dir, spec, out, stops)
	state.Status, state.Ended, state.Truncated = status, time.Now().UnixMilli(), out.Truncated()
	if known {
		state.Exit = &code
	}
	_ = out.Close()
	if err := writeState(dir, state); err != nil {
		return 6
	}
	return 0
}

func run(dir string, spec Spec, out io.Writer, stops <-chan os.Signal) (Status, int, bool) {
	proc, err := startCommand(spec, out)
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
		proc.Cleanup()
		return status, 0, false
	}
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
