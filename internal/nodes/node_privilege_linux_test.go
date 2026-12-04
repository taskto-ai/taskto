package nodes

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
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

func acceptThatProtects(protectErr *error) nodeAccept {
	return func(_, _, _ int, protect func() error, _ func()) (*os.File, *os.File, error) {
		*protectErr = protect()
		return nil, nil, *protectErr
	}
}

func TestTheNodeEntryRefusesRootBeforeItTouchesADescriptor(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("this runs as root, in a container")
	}
	err := NodeEntryWith(NodeOptions{})
	if !errors.Is(err, errNodeRoot) {
		t.Fatalf("the entry as root: %v", err)
	}
	if inheritedNodeChild.claimed.Load() {
		t.Fatal("the entry claimed the inherited descriptors before it refused root")
	}
}

func TestTheNodeRefusesAPasswordlessEscalationBeforeItSignalsReadiness(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a root process is refused first")
	}
	for _, name := range []string{"sudo", "doas"} {
		t.Run(name, func(t *testing.T) {
			stubOnPath(t, name, "exit 0")
			var protectErr error
			ran := false
			err := enterNode(acceptThatProtects(&protectErr), func(_ context.Context, _ NodeOptions, _, _ *os.File, _ func() (gateIdentity, error), _ time.Time) error {
				ran = true
				return nil
			}, NodeOptions{})
			if err == nil || !strings.Contains(err.Error(), "act as root") || !strings.Contains(err.Error(), name) {
				t.Fatalf("the entry with a passwordless %s: %v", name, err)
			}
			if ran {
				t.Fatal("the node went on after a refused privilege check")
			}
		})
	}
}

func TestTheNodeTakesAnUnfinishedPrivilegeCheckAsARefusal(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a root process is refused first")
	}
	stubOnPath(t, "sudo", "exec sleep 5")
	old := nodePrivilegeBudget
	nodePrivilegeBudget = 300 * time.Millisecond
	defer func() { nodePrivilegeBudget = old }()
	began := time.Now()
	err := checkNodePrivileges()
	if err == nil || !strings.Contains(err.Error(), "did not finish in time") {
		t.Fatalf("a check that ran out of time: %v", err)
	}
	if time.Since(began) > 3*time.Second {
		t.Fatalf("the check took %v of a 300ms budget", time.Since(began))
	}
}

func TestTheNodeTakesAProbeThatRunsOutItsTimeAsARefusal(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a root process is refused first")
	}
	stubOnPath(t, "sudo", "exec sleep 20")
	began := time.Now()
	err := checkNodePrivileges()
	if err == nil || !strings.Contains(err.Error(), "did not finish in time") {
		t.Fatalf("two probes that each ran out their time: %v", err)
	}
	if time.Since(began) > 8*time.Second {
		t.Fatalf("the check took %v", time.Since(began))
	}
}
