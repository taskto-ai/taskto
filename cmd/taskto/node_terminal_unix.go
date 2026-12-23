//go:build linux || darwin

package main

import (
	"fmt"
	"os"

	"taskto.ai/taskto/internal/nodes"
)

const nodeTerminalUsage = "usage: taskto node terminal on | off | status"

var nodeShells []string

func setNodeTerminal(state *nodes.NodeState, on bool, _ string) error {
	return nodes.SetNodeTerminals(state.Root, on)
}

func nodeTerminalStatus(state *nodes.NodeState) (string, error) {
	on, err := nodes.NodeTerminalsOn(state.Root)
	if on {
		return "on", err
	}
	return "off", err
}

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
