package main

import (
	"errors"
	"testing"
)

func TestTheProtectedNodeOnAMacIsUpdatedByRoot(t *testing.T) {
	if !rootUpdatesTheProtectedNode {
		t.Fatal("root may not update the protected node on a Mac")
	}
	if err := refuseRootUpdate(0, []string{"update"}, rootUpdatesTheProtectedNode); err != nil {
		t.Fatalf("root's update was refused: %v", err)
	}
}

func TestTheProtectedUpdateTakesNoArgumentsAndRunsOnce(t *testing.T) {
	failure := errors.New("update failed")
	calls := 0
	update := func() error { calls++; return failure }
	if err := runProtectedUpdate(nil, update); !errors.Is(err, failure) || calls != 1 {
		t.Fatalf("update: err=%v calls=%d", err, calls)
	}
	for _, args := range [][]string{{"--check"}, {"v1.2.3"}, {"--yes"}} {
		if err := runProtectedUpdate(args, update); err == nil || calls != 1 {
			t.Errorf("%v: err=%v calls=%d", args, err, calls)
		}
	}
}

func TestOnlyTheUpdateWordReachesTheProtectedUpdate(t *testing.T) {
	for _, args := range [][]string{nil, {"install"}, {"uninstall"}, {"doctor"}, {"Update"}, {"unknown"}} {
		if handled, err := updateProtected(args); handled || err != nil {
			t.Errorf("%v: handled=%v err=%v", args, handled, err)
		}
	}
	if handled, err := updateProtected([]string{"update", "extra"}); !handled || err == nil {
		t.Errorf("update with an argument: handled=%v err=%v", handled, err)
	}
}

func TestTheProtectedCommandsOfAMacReachTheDaemonWithTheProgramsVersion(t *testing.T) {
	was, wasInstall, wasUpdate := version, daemonInstall, daemonUpdate
	t.Cleanup(func() { version, daemonInstall, daemonUpdate = was, wasInstall, wasUpdate })
	version = "v7.8.9"
	var installed, updated []string
	daemonInstall = func(login, v string) error { installed = append(installed, login+" "+v); return nil }
	daemonUpdate = func(v string) error { updated = append(updated, v); return nil }
	if err := runProtectedNode([]string{"install", "--user", "alex"}); err != nil {
		t.Fatal(err)
	}
	if err := runProtectedNode([]string{"update"}); err != nil {
		t.Fatal(err)
	}
	if len(installed) != 1 || installed[0] != "alex v7.8.9" || len(updated) != 1 || updated[0] != "v7.8.9" {
		t.Fatalf("install %v, update %v", installed, updated)
	}
	if err := runProtectedNode([]string{"update", "--check"}); err == nil || len(updated) != 1 {
		t.Fatalf("an update with an argument: err=%v updates=%v", err, updated)
	}
}
