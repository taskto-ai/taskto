//go:build linux || darwin || windows

package nodes

func NodePaused(state *NodeState) (bool, error) {
	settings, err := peekNodeSettings(state.dir())
	return settings.Paused, err
}

func SetNodePaused(state *NodeState, paused bool) error {
	return changeNodeSettings(state.dir(), func(settings *NodeSettings) error {
		settings.Paused = paused
		return nil
	})
}

func PauseSwitch(state *NodeState) func() bool {
	return func() bool {
		paused, err := NodePaused(state)
		return paused || err != nil
	}
}
