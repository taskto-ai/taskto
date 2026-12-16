//go:build unix

package cliworker

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

func TestTerminalNeverStartsOnLocalWorker(t *testing.T) {
	for _, unsafe := range []bool{true, false} {
		w := Worker{cfg: Config{terminalIdle: time.Minute, UnsafePrivileged: unsafe}}
		if _, err := w.OpenTerminal(t.Context(), TerminalOwner{}, TerminalSize{}); !errors.Is(err, ErrTerminalDisabled) {
			t.Fatal(err)
		}
	}
}

func TestTerminalReplayByByteOffset(t *testing.T) {
	lifetime, endSession := context.WithCancel(t.Context())
	defer endSession()
	w, account := newFixtureWorker(t)
	term := &Terminal{worker: w, owner: TerminalOwner{Account: account}, lifetime: lifetime, ctx: lifetime, history: make([]byte, terminalHistory)}
	output := make([]byte, 3*256*1024+123)
	for i := range output {
		output[i] = byte(i % 251)
	}
	for left := output; len(left) > 0; {
		n := min(19451, len(left))
		term.appendOutput(left[:n])
		left = left[n:]
	}
	end := int64(len(output))
	oldest := end - 256*1024
	for _, cursor := range []int64{0, oldest - 1, oldest, oldest + 1, end - 12} {
		for cursor < end {
			start, data, err := term.Read(t.Context(), cursor)
			if err != nil || start != max(oldest, cursor) || len(data) == 0 || len(data) > 32768 {
				t.Fatalf("read at %d: start %d, size %d, error %v", cursor, start, len(data), err)
			}
			cursor = start + int64(len(data))
			if !bytes.Equal(data, output[start:cursor]) {
				t.Fatalf("wrong replay from %d to %d", start, cursor)
			}
			clear(data)
		}
	}
	for _, cursor := range []int64{-1, end + 1} {
		if _, _, err := term.Read(t.Context(), cursor); !errors.Is(err, ErrTerminalCursor) {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if _, _, err := term.Read(ctx, end); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	term.appendOutput([]byte("after detach"))
	start, data, err := term.Read(t.Context(), end)
	if err != nil || start != end || string(data) != "after detach" {
		t.Fatalf("reattached: %d %q %v", start, data, err)
	}
	endSession()
	if _, _, err := term.Read(t.Context(), 0); !errors.Is(err, ErrTerminalEnded) {
		t.Fatal(err)
	}
}
