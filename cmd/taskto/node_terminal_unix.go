//go:build linux || darwin

package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"taskto.ai/taskto/internal/nodes"
)

var nodeTerminalOut io.Writer = os.Stdout

const (
	terminalOnText = `terminals are on: from taskto you can now open a shell on this computer.
It can reach everything your account can, and what is typed and shown passes through the taskto server.
It also has to be turned on in taskto, in Settings, Computers. To turn it off: taskto node terminal off
`
	terminalOffText = "terminals are off: a running node ends any open one within a few seconds\n"
)

func withNodeTerminals(opts nodes.NodeOptions, state *nodes.NodeState) nodes.NodeOptions {
	config := nodes.NodeTerminalsConfig{State: state, Report: func(message string) { fmt.Fprintf(os.Stderr, "taskto node: %s\n", message) }}
	opts.Terminals = nodes.NewNodeTerminalsFactory(config)
	sweep := opts.Sweep
	opts.Sweep = func() error {
		config.Sweep()
		if sweep == nil {
			return nil
		}
		return sweep()
	}
	return opts
}

func runNodeTerminal(args []string, stdout io.Writer, open func() (*nodes.NodeState, error)) error {
	if len(args) != 1 || args[0] != "on" && args[0] != "off" && args[0] != "status" {
		return errors.New("usage: taskto node terminal on | off | status")
	}
	state, err := open()
	if err != nil {
		return err
	}
	defer state.Close()
	if args[0] == "status" {
		on, err := nodes.NodeTerminalsOn(state.Root)
		if err != nil {
			return err
		}
		word := "off"
		if on {
			word = "on"
		}
		_, err = fmt.Fprintln(stdout, word)
		return err
	}
	text := terminalOffText
	if args[0] == "on" {
		text = terminalOnText
	}
	if err := nodes.SetNodeTerminals(state.Root, args[0] == "on"); err != nil {
		return err
	}
	_, err = io.WriteString(stdout, text)
	return err
}
