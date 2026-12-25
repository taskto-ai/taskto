//go:build linux || darwin || windows

package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"taskto.ai/taskto/internal/nodes"
)

var nodePauseOut io.Writer = os.Stdout

const (
	pausedText  = "this computer is paused: what runs goes on, and nothing new starts until taskto node resume"
	resumedText = "this computer takes new work again"
)

func isNodePause(word string) bool { return word == "pause" || word == "resume" }

func runNodePause(args []string, stdout io.Writer, open func() (*nodes.NodeState, error)) error {
	if len(args) != 1 || !isNodePause(args[0]) {
		return errors.New("usage: taskto node pause | resume")
	}
	state, err := open()
	if err != nil {
		return err
	}
	defer func() { _ = state.Close() }()
	paused, text := args[0] == "pause", resumedText
	if paused {
		text = pausedText
	}
	if err := nodes.SetNodePaused(state, paused); err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, text)
	return err
}
