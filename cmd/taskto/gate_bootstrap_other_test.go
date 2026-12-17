//go:build !linux && !darwin

package main

import "testing"

func TestGateBootstrapUnsupported(t *testing.T) {
	if err := runGateBootstrap(nil); err == nil {
		t.Fatal("gate bootstrap succeeded on an unsupported platform")
	}
	if got := subcommand("internal-gate-bootstrap", nil); got != 1 {
		t.Fatalf("exit = %d, want 1", got)
	}
}
