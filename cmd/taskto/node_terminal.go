//go:build linux || darwin || windows

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"

	"taskto.ai/taskto/internal/nodes"
)

var nodeTerminalOut io.Writer = os.Stdout

const (
	terminalOnText = `terminals are on: from taskto you can now open a shell on this computer.
It can reach everything your account can, and what is typed and shown passes through the taskto server.
taskto also asks you to turn it on there. To turn it off here: taskto node terminal off
`
	terminalOffText = "terminals are off: a running node ends any open one within a few seconds\n"
)

func runNodeTerminal(args []string, stdout io.Writer, open func() (*nodes.NodeState, error)) error {
	shell := ""
	if len(args) == 2 && args[0] == "on" && slices.Contains(nodeShells, args[1]) {
		args, shell = args[:1], args[1]
	}
	if len(args) != 1 || args[0] != "on" && args[0] != "off" && args[0] != "status" {
		return errors.New(nodeTerminalUsage)
	}
	state, err := open()
	if err != nil {
		return err
	}
	defer func() { _ = state.Close() }()
	if args[0] == "status" {
		word, err := nodeTerminalStatus(state)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(stdout, word)
		return err
	}
	text := terminalOffText
	if args[0] == "on" {
		text = terminalOnText
	}
	if err := setNodeTerminal(state, args[0] == "on", shell); err != nil {
		return err
	}
	_, err = io.WriteString(stdout, text)
	return err
}
