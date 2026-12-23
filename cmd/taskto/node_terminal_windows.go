package main

import (
	"taskto.ai/taskto/internal/nodes"
	"taskto.ai/taskto/internal/shellterm"
)

const nodeTerminalUsage = "usage: taskto node terminal on [powershell | pwsh | cmd] | off | status"

var nodeShells = shellterm.Shells

func setNodeTerminal(state *nodes.NodeState, on bool, shell string) error {
	if !on {
		return nodes.SetNodeTerminals(state, false)
	}
	if shell == "" {
		shell = shellterm.DefaultShell
	}
	return nodes.UseNodeShell(state, shell)
}

func nodeTerminalStatus(state *nodes.NodeState) (string, error) {
	on, err := nodes.NodeTerminalsOn(state)
	if err != nil || !on {
		return "off", err
	}
	shell, err := nodes.NodeShell(state)
	return "on " + shell, err
}
