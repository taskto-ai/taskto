//go:build linux || darwin

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/db"
)

type cliLoginWorld struct {
	data, bin string
	problems  []string
	result    error
	runs      []cliworker.NodeSignIn
	out       bytes.Buffer
}

func newCLILoginWorld(t *testing.T) *cliLoginWorld {
	t.Helper()
	w := &cliLoginWorld{data: t.TempDir(), bin: t.TempDir()}
	for _, path := range []string{filepath.Join(w.data, db.FileName), filepath.Join(w.bin, "claude"), filepath.Join(w.bin, "codex")} {
		if err := os.WriteFile(path, nil, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", w.bin)
	return w
}

func (w *cliLoginWorld) login(env map[string]string, args ...string) error {
	l := cliLogin{
		problems: func(context.Context) []string { return w.problems },
		run: func(s cliworker.NodeSignIn) error {
			w.runs = append(w.runs, s)
			return w.result
		},
	}
	getenv := func(name string) string {
		if v, ok := env[name]; ok {
			return v
		}
		return map[string]string{"PATH": w.bin, "TERM": "xterm"}[name]
	}
	return l.start(context.Background(), args, getenv, &w.out, &bytes.Buffer{})
}

func TestCLILoginSignsInWhereTheServerKeepsTheAccount(t *testing.T) {
	w := newCLILoginWorld(t)
	if err := w.login(nil, "claude", "-data-dir", w.data); err != nil {
		t.Fatal(err)
	}
	if err := w.login(map[string]string{"TASKTO_DATA_DIR": w.data}, "codex", "--account", "3"); err != nil {
		t.Fatal(err)
	}
	if len(w.runs) != 2 {
		t.Fatalf("%+v", w.runs)
	}
	for i, want := range []struct {
		cli    cliworker.CLI
		number int
	}{{cliworker.Claude, 1}, {cliworker.Codex, 3}} {
		if got := w.runs[i]; got.CLI != want.cli || got.Number != want.number || got.State != w.data || got.Bin != filepath.Join(w.bin, string(want.cli)) || got.Path != w.bin || got.Term != "xterm" {
			t.Errorf("%+v", got)
		}
	}
	if !strings.Contains(w.out.String(), "press Check again") {
		t.Errorf("%q", w.out.String())
	}
}

func TestCLILoginRefusesWhatItDoesNotKnow(t *testing.T) {
	w := newCLILoginWorld(t)
	for _, args := range [][]string{nil, {"bash"}, {"antigravity"}, {"opencode"}, {"claude", "extra"}, {"claude", "-account", "0"}, {"claude", "-account", "10"}, {"claude", "-slot", "2"}, {"-account", "2"}} {
		if err := w.login(map[string]string{"TASKTO_DATA_DIR": w.data}, args...); err == nil {
			t.Errorf("%q was accepted", args)
		}
	}
	if err := w.login(nil, "grok", "-data-dir", w.data); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Errorf("a program that is missing: %v", err)
	}
	if err := w.login(nil, "claude", "-data-dir", t.TempDir()); err == nil || !strings.Contains(err.Error(), "-data-dir") {
		t.Errorf("a folder with no server: %v", err)
	}
	if len(w.runs) != 0 {
		t.Fatalf("%+v", w.runs)
	}
}

func TestCLILoginIsOnlyForLocalMode(t *testing.T) {
	w := newCLILoginWorld(t)
	for _, mode := range []string{"off", "container", "local-unsafe"} {
		env := map[string]string{"TASKTO_CLI_WORKERS": mode, "TASKTO_CLI_WORKER_SOCKET": "/run/worker.sock"}
		if err := w.login(env, "claude", "-data-dir", w.data); !errors.Is(err, errCLILoginMode) {
			t.Errorf("%s: %v", mode, err)
		}
	}
	if len(w.runs) != 0 {
		t.Fatalf("%+v", w.runs)
	}
}

func TestCLILoginIsRefusedToWhoCanActAsRoot(t *testing.T) {
	w := newCLILoginWorld(t)
	w.problems = []string{"sudo works without a password"}
	if err := w.login(nil, "claude", "-data-dir", w.data); err == nil || !strings.Contains(err.Error(), "sudo works") || len(w.runs) != 0 {
		t.Fatalf("%v, %+v", err, w.runs)
	}
}

func TestACLILoginThatDidNotFinishSaysNothingOfAConnection(t *testing.T) {
	w := newCLILoginWorld(t)
	w.result = cliworker.ErrSignInUnfinished
	if err := w.login(nil, "claude", "-data-dir", w.data); !errors.Is(err, cliworker.ErrSignInUnfinished) || w.out.Len() != 0 {
		t.Fatalf("%q, %v", w.out.String(), err)
	}
}

func TestTheServerAndCLILoginShareTheirLocksAndTheCommandIsReached(t *testing.T) {
	raw, err := os.ReadFile("cliworkers.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "LoginState:       filepath.Dir(root),") {
		t.Error("the server's worker takes no sign-in lock")
	}
	if code := subcommand("cli-login", nil); code != 1 {
		t.Errorf("without arguments: %d", code)
	}
}
