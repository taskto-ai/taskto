package nodes

import (
	"errors"
	"io"
	"time"

	"golang.org/x/sys/windows"
)

const nodeConfigLockWait = 5 * time.Second

func nodeSettingAvailable(name string) bool { return name == "updates" }

func readNodeConfig(state *NodeState) (NodeSettings, error) {
	file, err := state.policy().Open(state.Path, nodeConfigFile)
	if notThere(err) {
		return NodeSettings{}, nil
	}
	if err != nil {
		return NodeSettings{}, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, nodeConfigMaxBytes+1))
	if err != nil || len(data) > nodeConfigMaxBytes {
		return NodeSettings{}, errNodeConfigRead
	}
	settings, err := parseNodeConfig(data)
	if err != nil {
		return NodeSettings{}, errors.Join(errNodeConfigInvalid, err)
	}
	return settings, nil
}

var (
	errNodeConfigRead    = errors.New("node.json cannot be read or is too large")
	errNodeConfigInvalid = errors.New("node.json is not valid")
	errNodeConfigBusy    = errors.New("another taskto node command is changing the settings")
)

func LoadNodeSettings(state *NodeState) (NodeSettings, error) {
	return readNodeConfig(state)
}

func SaveNodeSettings(state *NodeState, settings NodeSettings) error {
	data, err := renderNodeConfig(settings)
	if err != nil {
		return err
	}
	return state.policy().Replace(state.Path, nodeConfigFile, data)
}

func lockNodeConfig(state *NodeState) (func(), error) {
	deadline := time.Now().Add(nodeConfigLockWait)
	for {
		lock, err := state.policy().Lock(state.Path, nodeConfigLockFile)
		if err == nil {
			return func() { _ = lock.Close() }, nil
		}
		if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			return nil, err
		}
		if time.Now().After(deadline) {
			return nil, errNodeConfigBusy
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func ChangeNodeSetting(state *NodeState, key, value string, unset bool) error {
	if _, err := lookupNodeSetting(key); err != nil {
		return err
	}
	unlock, err := lockNodeConfig(state)
	if err != nil {
		return err
	}
	defer unlock()
	settings, err := readNodeConfig(state)
	if err != nil {
		return err
	}
	if err := applyNodeSetting(&settings, key, value, unset); err != nil {
		return err
	}
	return SaveNodeSettings(state, settings)
}
