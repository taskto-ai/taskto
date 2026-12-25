//go:build unix

package cliworker_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func TestTheComputerSaysWhichAccountsAreSignedIn(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "planted")
	h := newNode(t, nil)
	ask := func(cli cliworker.CLI, number int) bool {
		t.Helper()
		in, err := signInOn(h, cli, number).SignedIn(t.Context())
		if err != nil {
			t.Fatalf("%s %d: %v", cli, number, err)
		}
		return in
	}
	before := treeOf(t, h.state)
	if ask(cliworker.Claude, 1) || !slices.Equal(before, treeOf(t, h.state)) {
		t.Fatal("a computer with no account is signed in, or was changed by the question")
	}
	for _, cli := range []cliworker.CLI{cliworker.Claude, cliworker.Codex} {
		dir := h.prep(t, cli, "2", clitest.Scenario{})
		if ask(cli, 1) || ask(cli, 2) {
			t.Fatalf("%s is signed in before anyone did", cli)
		}
		if cli != cliworker.Claude {
			continue
		}
		s := signInOn(h, cli, 2)
		s.Stdin = typed(t, clitest.GoodCode+"\n")
		if err := s.Run(); err != nil {
			t.Fatal(err)
		}
		if !ask(cli, 2) || ask(cli, 1) {
			t.Fatalf("%s: the second account alone is signed in", cli)
		}
		for _, call := range clitest.AuthCalls(t, dir) {
			if slices.ContainsFunc(call.Env, func(v string) bool { return strings.HasSuffix(v, "=planted") }) {
				t.Errorf("the CLI was given %q", call.Env)
			}
		}
	}
	grok := h.prep(t, cliworker.Grok, "", clitest.Scenario{})
	if ask(cliworker.Grok, 1) {
		t.Fatal("grok is signed in with no credential")
	}
	if err := os.WriteFile(filepath.Join(grok, "auth.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !ask(cliworker.Grok, 1) {
		t.Fatal("grok's credential was not seen")
	}
}

func TestAStatusThatCannotBeReadIsAnError(t *testing.T) {
	h := newNode(t, nil)
	h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	bin := filepath.Join(t.TempDir(), "claude")
	for name, script := range map[string]string{"garbage": "echo hello\n", "a failure": "exit 3\n", "nothing in time": "sleep 60\n"} {
		if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+script), 0o700); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		s := signInOn(h, cliworker.Claude, 1)
		s.Bin = bin
		in, err := s.SignedIn(ctx)
		cancel()
		if in || err == nil {
			t.Errorf("%s: %v %v", name, in, err)
		}
	}
	t.Cleanup(cliworker.SetSignInUIDForTest(0))
	if _, err := signInOn(h, cliworker.Claude, 1).SignedIn(t.Context()); !errors.Is(err, cliworker.ErrSignInAsRoot) {
		t.Errorf("as root: %v", err)
	}
}
