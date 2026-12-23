package cliworker

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestASignInLockIsNamedOnlyByAKnownCLIAndAccountNumber(t *testing.T) {
	for _, c := range []struct {
		cli  CLI
		slot Slot
	}{
		{"", ""}, {"../claude", ""}, {"claude/../../x", ""}, {"vi", ""}, {openCode, ""},
		{Claude, "1"}, {Claude, "10"}, {Claude, "s4"}, {Claude, "../2"}, {Claude, "2/../../x"}, {Claude, "+2"},
	} {
		state := t.TempDir()
		unlock, err := lockLogin(state, c.cli, c.slot)
		if !errors.Is(err, errLoginLockName) || unlock != nil {
			t.Errorf("%q %q: %v, want a refusal", c.cli, c.slot, err)
		}
		if made, err := os.ReadDir(state); err != nil || len(made) != 0 {
			t.Errorf("%q %q made %v (%v)", c.cli, c.slot, made, err)
		}
	}
	for name, c := range map[string]struct {
		cli  CLI
		slot Slot
	}{"claude-1.lock": {Claude, ""}, "codex-2.lock": {Codex, "2"}, "grok-9.lock": {Grok, "9"}} {
		state := t.TempDir()
		unlock, err := lockLogin(state, c.cli, c.slot)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(state, "login-locks", name)); err != nil {
			t.Error(err)
		}
		if _, err := lockLogin(state, c.cli, c.slot); !errors.Is(err, ErrLoginInProgress) {
			t.Errorf("a second sign-in of %s: %v", name, err)
		}
		unlock()
	}
}
