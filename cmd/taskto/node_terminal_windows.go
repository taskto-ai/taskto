package main

import (
	"taskto.ai/taskto/internal/nodereport"
	"taskto.ai/taskto/internal/nodes"
	"taskto.ai/taskto/internal/shellterm"
)

const nodeTerminalUsage = "usage: taskto node terminal on [powershell | pwsh | cmd] | off | status [--json]"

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

func nodeTerminalStatus(state *nodes.NodeState) (nodereport.Terminal, error) {
	on, err := nodes.NodeTerminalsOn(state)
	if err != nil || !on {
		return nodereport.Terminal{}, err
	}
	shell, err := nodes.NodeShell(state)
	return nodereport.Terminal{On: true, Shell: shell}, err
}
