//go:build unix

package cliworker_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
)

func newPrecheck(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t, nil)
	h.introduce(t, 1, 2)
	return h
}

func TestPrecheckReportsExitAndOutput(t *testing.T) {
	h := newPrecheck(t)
	res, err := h.w.Precheck(context.Background(), acct(1), "echo news; exit 3")
	if err != nil {
		t.Fatal(err)
	}
	if res.Exit != 3 || strings.TrimSpace(res.Output) != "news" || res.TimedOut || res.Truncated {
		t.Fatalf("result = %+v", res)
	}
}

func TestPrecheckRunsInTheOwnersHomeWithACleanEnvironment(t *testing.T) {
	t.Setenv("TASKTO_PRECHECK_SECRET", "leaked")
	h := newPrecheck(t)
	res, err := h.w.Precheck(context.Background(), acct(1), "pwd; env")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Output, "leaked") || strings.Contains(res.Output, "TASKTO_") {
		t.Fatalf("the server's environment reached the command: %q", res.Output)
	}
	home := h.home(1).Home
	resolved, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(res.Output, resolved+"\n") || !strings.Contains(res.Output, "HOME="+home+"\n") {
		t.Fatalf("the command didn't run in the owner's home %q: %q", home, res.Output)
	}
	res, err = h.w.Precheck(context.Background(), acct(2), "pwd")
	if err != nil {
		t.Fatal(err)
	}
	other, err := filepath.EvalSymlinks(h.home(2).Home)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(res.Output) != other || other == resolved {
		t.Fatalf("another owner's command ran in %q, want %q", res.Output, other)
	}
}

func TestPrecheckBoundsItsOutput(t *testing.T) {
	h := newPrecheck(t)
	res, err := h.w.Precheck(context.Background(), acct(1), "yes x | head -c 200000")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated || len(res.Output) != cliworker.PrecheckMaxOutput {
		t.Fatalf("output %d bytes, truncated %v", len(res.Output), res.Truncated)
	}
}

func TestPrecheckRefusesABadCommandAndAnUnknownAccount(t *testing.T) {
	h := newPrecheck(t)
	for _, command := range []string{"", "   ", "echo \x00", strings.Repeat("a", cliworker.PrecheckMaxCommand+1)} {
		if _, err := h.w.Precheck(context.Background(), acct(1), command); err == nil {
			t.Fatalf("command %q was run", command)
		}
	}
	bad := acct(1)
	bad.Identity = ""
	if _, err := h.w.Precheck(context.Background(), bad, "true"); err == nil {
		t.Fatal("an invalid account ran a command")
	}
}

func TestPrecheckStopsWithItsContext(t *testing.T) {
	h := newPrecheck(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := h.w.Precheck(ctx, acct(1), "sleep 30"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestPrecheckThroughTheWorkerAPI(t *testing.T) {
	h := newPrecheck(t)
	dir, err := os.MkdirTemp("/tmp", "pc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "w.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h.w.Handler(), ReadHeaderTimeout: time.Minute}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	remote := cliworker.NewRemote(socket)
	res, err := remote.Precheck(context.Background(), acct(1), "echo remote; exit 10")
	if err != nil {
		t.Fatal(err)
	}
	if res.Exit != 10 || strings.TrimSpace(res.Output) != "remote" {
		t.Fatalf("result = %+v", res)
	}
	if _, err := remote.Precheck(context.Background(), acct(1), ""); err == nil {
		t.Fatal("an empty command was sent through")
	}
}

func TestPrecheckIsRefusedOnAPairedComputer(t *testing.T) {
	node := cliworker.NewRemoteWith(http.DefaultClient)
	if _, err := node.Precheck(context.Background(), acct(1), "true"); !errors.Is(err, cliworker.ErrPrecheckUnsupported) {
		t.Fatalf("err = %v", err)
	}
}
