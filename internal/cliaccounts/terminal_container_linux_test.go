package cliaccounts

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
)

func TestTerminalContainer(t *testing.T) {
	if os.Getenv("TASKTO_TERMINAL_IT") != "1" {
		t.Skip("needs the isolated terminal worker")
	}
	e := terminalEnv(t)
	e.svc.terminals.dial = func(ctx context.Context, owner cliworker.TerminalOwner, size cliworker.TerminalSize) (terminalShell, error) {
		return cliworker.DialTerminal(ctx, owner, size)
	}
	ws, ready := e.connect(e.person, "open", "", 0)
	if ready.Type != "ready" || ready.ID == "" {
		t.Fatal(ready)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("other-container"), 0o644); err != nil {
		t.Fatal(err)
	}
	sendDesk(t, ws, terminalInput{Op: "input", Data: fmt.Sprintf("if test ! -e '%s'; then (exec -a taskto-terminal-isolation-test sleep 60) & job=$!; printf 'private-%%s\\n' running; fi\n", outside)})
	var cursor int64
	readUntil := func(want string) {
		t.Helper()
		var buf strings.Builder
		for !strings.Contains(buf.String(), want) {
			out := recvDesk(t, ws)
			if out.Type != "output" || out.Start != cursor {
				t.Fatalf("expected offset %d, got %+v", cursor, out)
			}
			buf.Write(out.Data)
			cursor += int64(len(out.Data))
		}
	}
	readUntil("private-running")
	procs, err := filepath.Glob("/proc/[0-9]*/cmdline")
	if err != nil || len(procs) == 0 {
		t.Fatalf("no client process list: %v", err)
	}
	for _, path := range procs {
		b, err := os.ReadFile(path)
		if err == nil && bytes.Contains(b, []byte("taskto-terminal-isolation-test")) {
			t.Fatal("shell job visible outside the terminal worker")
		}
	}
	sendDesk(t, ws, terminalInput{Op: "input", Data: "kill \"$job\"; printf 'before-%s\\n' detach; sleep .2; printf 'after-%s\\n' detach\n"})
	readUntil("before-detach")
	ws.Close()
	if _, event := e.connect(e.admin, "attach", ready.ID, cursor); event.Type != "gone" {
		t.Fatal("other user reached the shell")
	}
	ws, resumed := e.connect(e.person, "attach", ready.ID, cursor)
	if resumed.Type != "ready" || resumed.ID != ready.ID {
		t.Fatal(resumed.Type)
	}
	readUntil("after-detach")
	sendDesk(t, ws, terminalInput{Op: "resize", Rows: 35, Cols: 110})
	sendDesk(t, ws, terminalInput{Op: "input", Data: "stty size; exit\n"})
	readUntil("35 110\r\n")
	for {
		event := recvDesk(t, ws)
		if event.Type == "ended" {
			break
		}
		if event.Type != "output" {
			t.Fatal(event.Type)
		}
	}
	ws, again := e.connect(e.person, "open", "", 0)
	if again.Type != "ready" {
		t.Fatal(again.Type)
	}
	ws.Close()
	expect(t, e.person.do("POST", "/api/logout", struct{}{}), 204)
	deadline := time.Now().Add(3 * time.Second)
	for {
		h := e.svc.terminals
		h.mu.Lock()
		n := len(h.running)
		h.mu.Unlock()
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("detached terminal survived logout")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
