package main

import (
	"errors"
	"io"
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

type fakeConsole struct {
	mode  uint32
	trail []uint32
}

func (f *fakeConsole) modes() consoleModes {
	return consoleModes{
		get: func(windows.Handle) (uint32, error) { return f.mode, nil },
		set: func(_ windows.Handle, m uint32) error { f.mode = m; f.trail = append(f.trail, m); return nil },
	}
}

func TestEchoIsOffWhileTheCodeIsReadAndRestoredOnEveryExit(t *testing.T) {
	const original = windows.ENABLE_ECHO_INPUT | windows.ENABLE_LINE_INPUT | windows.ENABLE_PROCESSED_INPUT
	for name, result := range map[string]error{"success": nil, "failure": errors.New("no code")} {
		console := &fakeConsole{mode: original}
		err := withoutEcho(os.Stdin, console.modes(), func(io.Reader) error {
			if console.mode&windows.ENABLE_ECHO_INPUT != 0 || console.mode&windows.ENABLE_LINE_INPUT == 0 {
				t.Errorf("%s: echo is on while reading: %b", name, console.mode)
			}
			return result
		})
		if !errors.Is(err, result) || console.mode != original {
			t.Errorf("%s: %v, mode %b", name, err, console.mode)
		}
	}
}

func TestAPanicWhileReadingStillRestoresEcho(t *testing.T) {
	const original = windows.ENABLE_ECHO_INPUT | windows.ENABLE_LINE_INPUT
	console := &fakeConsole{mode: original}
	func() {
		defer func() { _ = recover() }()
		_ = withoutEcho(os.Stdin, console.modes(), func(io.Reader) error { panic("stop") })
	}()
	if console.mode != original {
		t.Fatalf("%b", console.mode)
	}
}

func TestInterruptRestoresEchoBeforeExiting(t *testing.T) {
	const original = windows.ENABLE_ECHO_INPUT | windows.ENABLE_LINE_INPUT
	console := &fakeConsole{mode: original}
	exited := make(chan uint32, 1)
	registered := make(chan chan<- os.Signal, 1)
	previousExit, previousNotify := exitOnInterrupt, notifyInterrupt
	exitOnInterrupt = func() { exited <- console.mode }
	notifyInterrupt = func(c chan<- os.Signal) { registered <- c }
	defer func() { exitOnInterrupt, notifyInterrupt = previousExit, previousNotify }()
	block := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		_ = withoutEcho(os.Stdin, console.modes(), func(io.Reader) error { <-block; return nil })
	}()
	(<-registered) <- os.Interrupt
	if mode := <-exited; mode != original {
		t.Fatalf("exited with echo mode %b", mode)
	}
	close(block)
	<-finished
}

func TestAPipedStdinIsLeftAlone(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	var got io.Reader
	if err := withoutEcho(r, consoleEcho, func(in io.Reader) error { got = in; return nil }); err != nil || got != io.Reader(r) {
		t.Fatal(err, got)
	}
}
