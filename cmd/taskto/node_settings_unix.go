//go:build linux || darwin

package main

import "taskto.ai/taskto/internal/nodes"

func changeNodeSetting(state *nodes.NodeState, key, value string, unset bool) error {
	return nodes.ChangeNodeSetting(state.Root, key, value, unset)
}

func loadNodeSettings(state *nodes.NodeState) (nodes.NodeSettings, error) {
	return nodes.LoadNodeSettings(state.Root)
}
