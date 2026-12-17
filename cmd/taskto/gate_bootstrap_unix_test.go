//go:build linux || darwin

package main

import (
	"errors"
	"testing"
)

func TestDispatchGateBootstrap(t *testing.T) {
	called := 0
	failure := errors.New("entry failed")
	entry := func() error { called++; return failure }
	if err := dispatchGateBootstrap(nil, entry); !errors.Is(err, failure) || called != 1 {
		t.Fatalf("entry: err=%v calls=%d", err, called)
	}
	for _, args := range [][]string{{""}, {"--help"}, {"--", "identity"}} {
		if err := dispatchGateBootstrap(args, entry); err == nil || called != 1 {
			t.Fatalf("args %q: err=%v calls=%d", args, err, called)
		}
	}
}

func TestGateBootstrapCommandRefusesArguments(t *testing.T) {
	if got := subcommand("internal-gate-bootstrap", []string{"--help"}); got != 1 {
		t.Fatalf("exit = %d, want 1", got)
	}
}
