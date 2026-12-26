//go:build linux || darwin || windows

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"taskto.ai/taskto/internal/nodereport"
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
	word, shell, known := parseNodeTerminal(args)
	if !known {
		return errors.New(nodeTerminalUsage)
	}
	state, err := open()
	if err != nil {
		return err
	}
	defer func() { _ = state.Close() }()
	if word == "status" {
		status, err := nodeTerminalStatus(state)
		if err != nil {
			return err
		}
		if shell == nodereport.Flag {
			return nodereport.Write(stdout, status)
		}
		text := "off"
		if status.On {
			text = strings.TrimSpace("on " + status.Shell)
		}
		_, err = fmt.Fprintln(stdout, text)
		return err
	}
	text := terminalOffText
	if word == "on" {
		text = terminalOnText
	}
	if err := setNodeTerminal(state, word == "on", shell); err != nil {
		return err
	}
	_, err = io.WriteString(stdout, text)
	return err
}

func parseNodeTerminal(args []string) (word, shell string, known bool) {
	switch len(args) {
	case 1:
		return args[0], "", slices.Contains([]string{"on", "off", "status"}, args[0])
	case 2:
		if args[0] == "status" {
			return args[0], args[1], args[1] == nodereport.Flag
		}
		return args[0], args[1], args[0] == "on" && slices.Contains(nodeShells, args[1])
	}
	return "", "", false
}
