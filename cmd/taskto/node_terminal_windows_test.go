package main

import (
	"bytes"
	"errors"
	"testing"

	"taskto.ai/taskto/internal/nodes"
)

func TestWindowsNodeTerminalTakesOneKnownWordAndAShellOfTheList(t *testing.T) {
	refused := errors.New("elevated")
	opened := false
	open := admittedNodeState(func() error { return refused }, func() (*nodes.NodeState, error) {
		opened = true
		return nil, errors.New("opened")
	})
	for _, args := range [][]string{{"on"}, {"on", "powershell"}, {"on", "pwsh"}, {"on", "cmd"}, {"off"}, {"status"}} {
		if err := runNodeTerminal(args, &bytes.Buffer{}, open); !errors.Is(err, refused) || opened {
			t.Errorf("%q: %v, state opened %v", args, err, opened)
		}
	}
	for _, args := range [][]string{nil, {""}, {"ON"}, {"on", "bash"}, {"on", `C:\Windows\System32\cmd.exe`}, {"on", "cmd", "/k"}, {"off", "cmd"}, {"status", "cmd"}, {"cmd"}} {
		if err := runNodeTerminal(args, &bytes.Buffer{}, open); err == nil || errors.Is(err, refused) || opened {
			t.Errorf("%q: %v, state opened %v", args, err, opened)
		}
	}
}
