//go:build linux || darwin

package main

import (
	"os"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/nodes"
)

func TestTheProtectedNodeRefusesToStartWhileTheAccountsServeHoldsTheStateAndReleasesItWhenItEnds(t *testing.T) {
	open := cliStateFixture(t, "")
	state := heldState(t, open)
	release, err := nodes.LockNodeState(state)
	if err != nil {
		t.Fatal(err)
	}
	was, wasEntry := openNodeState, nodeRunEntry
	t.Cleanup(func() { openNodeState, nodeRunEntry = was, wasEntry })
	openNodeState = func() (*nodes.NodeState, error) {
		root, err := os.OpenRoot(state.Path)
		return &nodes.NodeState{Root: root, Path: state.Path}, err
	}
	started := 0
	nodeRunEntry = func(nodes.NodeOptions) error { started++; return nil }
	err = runNodeGate([]string{"run"})
	if err == nil || !strings.Contains(err.Error(), "already running") || started != 0 {
		t.Fatalf("the protected node started beside the other: %v, started %d", err, started)
	}
	release()
	if err := runNodeGate([]string{"run"}); err != nil || started != 1 {
		t.Fatalf("after the other ended: %v, started %d", err, started)
	}
	release, err = nodes.LockNodeState(state)
	if err != nil {
		t.Fatalf("the protected node kept the lock after it ended: %v", err)
	}
	release()
}
