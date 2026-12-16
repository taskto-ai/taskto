package cliworker_test

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
)

func terminalListener(t *testing.T, h *isoHarness, uid int) string {
	t.Helper()
	path := h.layout.Root + "/test.sock"
	ln, err := new(net.ListenConfig).Listen(t.Context(), "unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go cliworker.ServeTerminalForTest(h.w, t.Context(), c, uid)
		}
	}()
	return path
}

func TestIsolationTerminalChannelPeer(t *testing.T) {
	h := terminalWorker(t, time.Minute)
	path := terminalListener(t, h, 65532)
	if term, err := cliworker.DialTerminalForTest(t.Context(), path, terminalOwner(1), terminalSize); err == nil {
		term.Close()
		t.Fatal("accepted another peer")
	}
	if h.w.HelperLaunchesForTest() != 0 {
		t.Fatal("launched a helper")
	}
}

func TestIsolationTerminalChannelLifetime(t *testing.T) {
	h := terminalWorker(t, time.Minute)
	path := terminalListener(t, h, 0)
	owner := terminalOwner(1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	term, err := cliworker.DialTerminalForTest(ctx, path, owner, terminalSize)
	if err != nil {
		t.Fatal(err)
	}
	local, ok := h.w.TerminalOf(owner, term.ID())
	if !ok {
		t.Fatal("missing terminal")
	}
	remoteSession(t, term)
	cancel()
	waitTerminal(t, local)
	if _, _, err := term.Read(t.Context(), 0); !errors.Is(err, cliworker.ErrTerminalEnded) {
		t.Fatal(err)
	}
	if err := term.Input([]byte("x")); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
	next := owner
	next.Account.Boot = cliworker.IdentityForTest(778)
	second, err := cliworker.DialTerminalForTest(t.Context(), path, next, terminalSize)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if _, err := cliworker.DialTerminalForTest(t.Context(), path, owner, terminalSize); err == nil {
		t.Fatal("stale boot")
	}
	if err := second.Input([]byte("printf 'final-%s\\n' bytes; exit\n")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-second.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not finish")
	}
	readRemote(t, second, 0, "final-bytes")
}

func TestIsolationTerminalChannelSupersededDropsBufferedOutput(t *testing.T) {
	h := terminalWorker(t, time.Minute)
	path := terminalListener(t, h, 0)
	owner := terminalOwner(1)
	term, err := cliworker.DialTerminalForTest(t.Context(), path, owner, terminalSize)
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	if err := term.Input([]byte("printf 'buffered-%s\\n' secret\n")); err != nil {
		t.Fatal(err)
	}
	pos := readRemote(t, term, 0, "buffered-secret")
	if pos == 0 {
		t.Fatal("no output")
	}
	next := owner
	next.Account.Boot = cliworker.IdentityForTest(779)
	second, err := cliworker.DialTerminalForTest(t.Context(), path, next, terminalSize)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	select {
	case <-term.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the superseded terminal did not stop")
	}
	_, data, err := term.Read(t.Context(), 0)
	if err == nil || errors.Is(err, io.EOF) || len(data) != 0 {
		t.Fatalf("output after the terminal was superseded: %q, %v", data, err)
	}
	if !errors.Is(err, cliworker.ErrTerminalEnded) {
		t.Fatal(err)
	}
}

func remoteSession(t *testing.T, term *cliworker.RemoteTerminal) {
	t.Helper()
	if err := term.Resize(cliworker.TerminalSize{Rows: 39, Cols: 105}); err != nil {
		t.Fatal(err)
	}
	if err := term.Input([]byte("stty size; printf 'pid=%d!\\n' $$\n")); err != nil {
		t.Fatal(err)
	}
	pos := readRemote(t, term, 0, "39 105\r\n")
	if err := term.Input([]byte("! cat /proc/self/cmdline && ! touch /tmp/worker-shared && ! touch /dev/shm/worker-shared && ! touch /dev/mqueue/worker-shared && test \"$UID\" -gt 65532 && printf 'safe-%s\\n' shell\n")); err != nil {
		t.Fatal(err)
	}
	readRemote(t, term, pos, "safe-shell")
}

func readRemote(t *testing.T, term *cliworker.RemoteTerminal, pos int64, want string) int64 {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var out strings.Builder
	for !strings.Contains(out.String(), want) {
		start, b, err := term.Read(ctx, pos)
		if err != nil || start != pos {
			t.Fatalf("at %d: %v waiting for %q in %q", start, err, want, out.String())
		}
		pos += int64(len(b))
		out.Write(b)
	}
	return pos
}

func TestTerminalContainer(t *testing.T) {
	if os.Getenv("TASKTO_TERMINAL_IT") != "1" {
		t.Skip("needs the terminal worker's private socket")
	}
	term, err := cliworker.DialTerminal(t.Context(), terminalOwner(1), terminalSize)
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	remoteSession(t, term)
}
