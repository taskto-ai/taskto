//go:build linux || darwin

package nodes

import (
	"strings"
	"testing"
)

func TestThePauseIsKeptInTheSettingsOnlyWhileItIsOn(t *testing.T) {
	r := newFolderRig(t)
	state := &NodeState{Root: r.state, Path: r.statePath}
	paused := PauseSwitch(state)
	if paused() {
		t.Fatal("a new computer is paused")
	}
	if err := ChangeNodeSetting(r.state, "cli.tunnel_grace", "7", false); err != nil {
		t.Fatal(err)
	}
	if err := SetNodePaused(state, true); err != nil {
		t.Fatal(err)
	}
	if !paused() {
		t.Fatal("the pause was not read")
	}
	if err := SetNodePaused(state, false); err != nil {
		t.Fatal(err)
	}
	data, err := r.state.ReadFile("node.json")
	if err != nil || paused() || strings.Contains(string(data), "paused") || !strings.Contains(string(data), "7") {
		t.Fatalf("%s %v", data, err)
	}
}

func TestSettingsThatCannotBeReadPauseTheComputer(t *testing.T) {
	r := newFolderRig(t)
	paused := PauseSwitch(&NodeState{Root: r.state, Path: r.statePath})
	for _, text := range []string{`{"paused":"yes"}`, `{"paused":1}`, `{"paused":null}`, `{`, `{"other":true}`} {
		if err := r.state.WriteFile("node.json", []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if !paused() {
			t.Errorf("%s let work start", text)
		}
	}
}
