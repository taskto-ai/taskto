//go:build linux || darwin

package shellterm

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
)

func TestASignInRunsInPlaceOfTheShellWithTheSameClosedStart(t *testing.T) {
	t.Setenv("TASKTO_TEST_SECRET", "planted")
	e := newEngine(t, func(c *Config) { c.Account.Shell = "/none/sh" })
	folder, err := OpenHome(e.cfg.Account)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = folder.Close() }()
	command, err := SignIn("grok", 4)
	if err != nil {
		t.Fatal(err)
	}
	term, err := e.Open(t.Context(), folder, command, testSize)
	if err != nil {
		t.Fatal(err)
	}
	report := probed(t, term)
	if want := []string{filepath.Base(testProgram()), "node", "login", "grok", "--account", "4"}; !slices.Equal(report.Argv, want) {
		t.Fatalf("started as %q, want %q", report.Argv, want)
	}
	want := e.cfg.environment()
	slices.Sort(want)
	slices.Sort(report.Env)
	if !slices.Equal(report.Env, want) || len(report.Descriptors) != 0 {
		t.Fatalf("environment %q, descriptors %v", report.Env, report.Descriptors)
	}
	<-term.Done()
	if term.Reason() != Exited {
		t.Fatalf("ended as %q", term.Reason())
	}
}

func TestASignInIsMadeOnlyFromTheClosedLists(t *testing.T) {
	t.Parallel()
	for _, agent := range []string{"", "Claude", "antigravity", "opencode", "sh", "claude ", "../claude", "claude\x00"} {
		if c, err := SignIn(agent, 1); !errors.Is(err, ErrCommand) || c != (Command{}) {
			t.Errorf("%q: %+v, %v", agent, c, err)
		}
	}
	for _, account := range []int64{-1, 0, 10, 1<<32 + 1} {
		if c, err := SignIn("claude", account); !errors.Is(err, ErrCommand) || c != (Command{}) {
			t.Errorf("account %d: %+v, %v", account, c, err)
		}
	}
}
