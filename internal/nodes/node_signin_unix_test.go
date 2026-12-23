//go:build linux || darwin

package nodes

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
)

func pairedState(t *testing.T) string {
	t.Helper()
	state := t.TempDir()
	identity := strings.Repeat("a", 32)
	if !cliowner.IsIdentity(identity) {
		t.Fatalf("%q is not an identity", identity)
	}
	accounts := filepath.Join(state, "cli", ".worker", "accounts")
	if err := os.MkdirAll(accounts, 0o700); err != nil {
		t.Fatal(err)
	}
	for path, v := range map[string]any{
		filepath.Join(state, "identity"):          map[string]any{"user": 1, "identity": identity},
		filepath.Join(accounts, identity+".json"): map[string]any{"home": 1 << 30},
	} {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return state
}

func signInScript(t *testing.T, mode os.FileMode) (dir, ran string) {
	t.Helper()
	dir, ran = t.TempDir(), filepath.Join(t.TempDir(), "ran")
	bin := filepath.Join(dir, "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"$*\" > "+ran+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(bin, mode); err != nil {
		t.Fatal(err)
	}
	return dir, ran
}

func TestSigningInRunsTheProgramTheNodeItselfWouldRun(t *testing.T) {
	dir, ran := signInScript(t, 0o755)
	c := NodeCLIConfig{State: pairedState(t), Dirs: []string{dir}}
	if err := SignInOnNode(c, cliworker.Claude, 1, SignInTerminal{}); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(ran); err != nil || strings.TrimSpace(string(got)) != "auth login --claudeai" {
		t.Fatalf("%q, %v", got, err)
	}
}

func TestSigningInRefusesAProgramOthersCanChangeAndOneThatIsMissing(t *testing.T) {
	dir, ran := signInScript(t, 0o777)
	c := NodeCLIConfig{State: pairedState(t), Dirs: []string{dir}}
	for _, cli := range []cliworker.CLI{cliworker.Claude, cliworker.Codex} {
		err := SignInOnNode(c, cli, 1, SignInTerminal{})
		if err == nil || !strings.Contains(err.Error(), "is not installed on this computer") {
			t.Errorf("%s: %v", cli, err)
		}
	}
	if _, err := os.Stat(ran); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a program others can change ran: %v", err)
	}
}
