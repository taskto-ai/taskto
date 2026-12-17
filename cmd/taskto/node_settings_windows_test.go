package main

import (
	"bytes"
	"errors"
	"testing"

	"taskto.ai/taskto/internal/nodes"
)

func TestWindowsNodeSettingsRefuseBeforeTheStateIsOpened(t *testing.T) {
	refused := errors.New("elevated")
	opened := false
	open := admittedNodeState(func() error { return refused }, func() (*nodes.NodeState, error) {
		opened = true
		return nil, errors.New("opened")
	})
	for _, args := range [][]string{{"show"}, {"set", "updates", "off"}, {"unset", "updates"}} {
		if err := runNodeSettings(args, &bytes.Buffer{}, open); !errors.Is(err, refused) || opened {
			t.Fatalf("%v: err %v, state opened %v", args, err, opened)
		}
	}
}
