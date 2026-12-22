package cliworker

import (
	"context"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func resizableTerminal(t *testing.T) (*Terminal, *os.File) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := terminalPeer(master, os.Getuid())
	if err != nil {
		master.Close()
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	term := &Terminal{ctx: ctx, cancel: cancel, done: make(chan struct{}), master: master, history: make([]byte, terminalHistory), idle: time.Minute, lastInput: time.Now()}
	go func() {
		defer close(term.done)
		term.run(terminalProcess{master: master, stop: func() { peer.Close() }, exited: make(chan struct{})})
	}()
	t.Cleanup(term.Close)
	return term, peer
}

func sizeAfterPeerWrites(t *testing.T, term *Terminal, peer *os.File, size TerminalSize, after int64) TerminalSize {
	t.Helper()
	if err := resizeTerminal(peer, size); err != nil {
		t.Fatal(err)
	}
	if _, err := peer.WriteString("$"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, _, err := term.Read(ctx, after); err != nil {
		t.Fatal(err)
	}
	got, err := sizeOfTerminal(term.master)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestAResizeSurvivesAShellWritingTheOldSizeBack(t *testing.T) {
	term, peer := resizableTerminal(t)
	before, resized := TerminalSize{Cols: 90, Rows: 30}, TerminalSize{Cols: 120, Rows: 44}
	if err := term.Resize(before); err != nil {
		t.Fatal(err)
	}
	if err := term.Resize(resized); err != nil {
		t.Fatal(err)
	}
	if got := sizeAfterPeerWrites(t, term, peer, before, 0); got != resized {
		t.Fatalf("the terminal has %+v after the old size was written back, want %+v", got, resized)
	}
}

func TestAProgramMaySetItsOwnSizeOnceAResizeHasSettled(t *testing.T) {
	term, peer := resizableTerminal(t)
	if err := term.Resize(TerminalSize{Cols: 120, Rows: 44}); err != nil {
		t.Fatal(err)
	}
	term.sizes.Lock()
	term.holdUntil = time.Now()
	term.sizes.Unlock()
	own := TerminalSize{Cols: 80, Rows: 24}
	if got := sizeAfterPeerWrites(t, term, peer, own, 0); got != own {
		t.Fatalf("the terminal has %+v, want the program's own %+v", got, own)
	}
}
