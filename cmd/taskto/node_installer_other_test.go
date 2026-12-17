//go:build !linux && !darwin

package main

import "testing"

func TestNodeInstallerUnsupported(t *testing.T) {
	if err := runNodeInstaller([]string{"person"}); err == nil {
		t.Fatal("installer succeeded on an unsupported platform")
	}
	if got := subcommand("internal-node-installer", []string{"person"}); got != 1 {
		t.Fatalf("exit = %d, want 1", got)
	}
}
