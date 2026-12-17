package main

import "taskto.ai/taskto/internal/nodes"

func admittedNodeState(admit func() error, open func() (*nodes.NodeState, error)) func() (*nodes.NodeState, error) {
	return func() (*nodes.NodeState, error) {
		if err := admit(); err != nil {
			return nil, err
		}
		return open()
	}
}

func changeNodeSetting(state *nodes.NodeState, key, value string, unset bool) error {
	return nodes.ChangeNodeSetting(state, key, value, unset)
}

func loadNodeSettings(state *nodes.NodeState) (nodes.NodeSettings, error) {
	return nodes.LoadNodeSettings(state)
}
