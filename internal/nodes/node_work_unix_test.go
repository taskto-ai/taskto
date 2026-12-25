//go:build linux || darwin

package nodes

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func stubOnPath(t *testing.T, name, body string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
}

func TestOnlyTheOrdinaryAccountTheNodeStartedAsIsAccepted(t *testing.T) {
	started := accountIDs{1000, 1000, 1000, 1000}
	for name, tc := range map[string]struct {
		now  accountIDs
		want error
	}{
		"the same account":  {started, nil},
		"root":              {accountIDs{0, 0, 0, 0}, errNodeRoot},
		"root in effect":    {accountIDs{1000, 0, 1000, 1000}, errNodeRoot},
		"another user":      {accountIDs{1001, 1001, 1000, 1000}, errNodeIdentity},
		"another in effect": {accountIDs{1000, 1001, 1000, 1000}, errNodeIdentity},
		"another group":     {accountIDs{1000, 1000, 0, 0}, errNodeIdentity},
		"a group in effect": {accountIDs{1000, 1000, 1000, 0}, errNodeIdentity},
	} {
		if err := started.ordinary(tc.now); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if os.Geteuid() != 0 && checkNodeIdentity() != nil {
		t.Error("this test's own account was refused")
	}
}

func TestTheIdentityCheckStartsNoProgram(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a root process is refused")
	}
	ran := filepath.Join(t.TempDir(), "ran")
	stubOnPath(t, "sudo", "touch "+ran)
	if err := checkNodeIdentity(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("sudo was run")
	}
}

func TestTheServedUserNodeAsksItsIdentityBeforeWorkAndSudoAtTheSlowInterval(t *testing.T) {
	state, home := newUserHome(t)
	host, seen := testUserHost(t, state, home)
	var identityLost, sudoFree atomic.Bool
	host.identity = failsWhile(&identityLost)
	host.privileges = failsWhile(&sudoFree)
	due := make(chan time.Time)
	host.probeAfter = func(time.Duration) <-chan time.Time { return due }
	ended := make(chan error, 1)
	swept := make(chan struct{})
	go func() {
		ended <- serveUserMode(t.Context(), NodeOptions{Sweep: func() error { close(swept); return nil }}, host)
	}()
	<-swept
	hold := WorkSwitch(state).Now
	if got := hold(); got != "" {
		t.Fatalf("an ordinary account is held: %q", got)
	}
	identityLost.Store(true)
	if got := hold(); got != "unsafe_account" {
		t.Fatalf("a lost identity: %q", got)
	}
	if err := SetNodePaused(state, true); err != nil {
		t.Fatal(err)
	}
	if got := hold(); got != "paused" || !WorkSwitch(state).AccountUnsafe() {
		t.Fatalf("paused on a lost identity: %q", got)
	}
	if err := SetNodePaused(state, false); err != nil {
		t.Fatal(err)
	}
	identityLost.Store(false)
	sudoFree.Store(true)
	if got := hold(); got != "" {
		t.Fatalf("sudo was asked for a piece of work: %q", got)
	}
	due <- time.Time{}
	eventually(t, "the slow check to hold new work", func() bool { return hold() == "unsafe_account" })
	sudoFree.Store(false)
	due <- time.Time{}
	eventually(t, "the slow check to let work start", func() bool { return hold() == "" })
	if said := seen.all(); len(said) < 4 || !strings.Contains(said[0], errNodeRoot.Error()) {
		t.Fatalf("the person was told %q", said)
	}
	select {
	case err := <-ended:
		t.Fatalf("the node ended: %v", err)
	default:
	}
}

func failsWhile(on *atomic.Bool) func() error {
	return func() error {
		if on.Load() {
			return errNodeRoot
		}
		return nil
	}
}
