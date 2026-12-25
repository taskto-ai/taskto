//go:build linux || darwin

package main

import (
	"bytes"
	"errors"
	"testing"

	"taskto.ai/taskto/internal/nodes"
)

func TestTheComputerIsPausedAndResumedByCommand(t *testing.T) {
	open := openTempState(t)
	for _, step := range []struct {
		word, says string
		paused     bool
	}{{"pause", pausedText, true}, {"pause", pausedText, true}, {"resume", resumedText, false}} {
		var out bytes.Buffer
		if err := runNodePause([]string{step.word}, &out, open); err != nil || out.String() != step.says+"\n" {
			t.Fatalf("%s: %q %v", step.word, out.String(), err)
		}
		state, err := open()
		if err != nil {
			t.Fatal(err)
		}
		paused, err := nodes.NodePaused(state)
		_ = state.Close()
		if err != nil || paused != step.paused {
			t.Fatalf("after %s: %v %v", step.word, paused, err)
		}
	}
}

func TestThePauseCommandTakesNothingElse(t *testing.T) {
	open := func() (*nodes.NodeState, error) {
		t.Error("the state was opened")
		return nil, errors.New("not to be opened")
	}
	for _, args := range [][]string{nil, {"stop"}, {"pause", "now"}, {"resume", "--force"}} {
		if runNodePause(args, &bytes.Buffer{}, open) == nil {
			t.Errorf("%q was accepted", args)
		}
	}
}
