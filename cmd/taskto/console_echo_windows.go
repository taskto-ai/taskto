package main

import (
	"io"
	"os"
	"os/signal"
	"sync"

	"golang.org/x/sys/windows"
)

type consoleModes struct {
	get func(windows.Handle) (uint32, error)
	set func(windows.Handle, uint32) error
}

var consoleEcho = consoleModes{
	get: func(h windows.Handle) (uint32, error) {
		var mode uint32
		err := windows.GetConsoleMode(h, &mode)
		return mode, err
	},
	set: windows.SetConsoleMode,
}

var (
	exitOnInterrupt = func() { os.Exit(1) }
	notifyInterrupt = func(c chan<- os.Signal) { signal.Notify(c, os.Interrupt) }
)

func withoutEcho(in *os.File, modes consoleModes, read func(io.Reader) error) error {
	handle := windows.Handle(in.Fd())
	mode, err := modes.get(handle)
	if err != nil {
		return read(in)
	}
	if err := modes.set(handle, mode&^windows.ENABLE_ECHO_INPUT); err != nil {
		return err
	}
	var once sync.Once
	restore := func() { once.Do(func() { _ = modes.set(handle, mode) }) }
	defer restore()
	interrupted := make(chan os.Signal, 1)
	notifyInterrupt(interrupted)
	done := make(chan struct{})
	defer func() { signal.Stop(interrupted); close(done) }()
	go func() {
		select {
		case <-interrupted:
			restore()
			exitOnInterrupt()
		case <-done:
		}
	}()
	return read(in)
}
