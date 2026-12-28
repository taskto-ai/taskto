package nodes

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/shellterm"
	"taskto.ai/taskto/internal/winsec"
)

const nodeConfigLockWait = 5 * time.Second

type nodeStateDir = *NodeState

func nodeSettingAvailable(name string) bool {
	switch name {
	case "browser.chrome", "browser.allow_lan", "cli.tunnel_grace", "cli.keep_awake", "updates":
		return true
	}
	return false
}

func nodeShellAvailable(name string) bool { return slices.Contains(shellterm.Shells, name) }

func readNodeConfig(state *NodeState) (NodeSettings, error) {
	data, found, err := readStateFile(state, nodeConfigFile, nodeConfigFile, nodeConfigMaxBytes)
	if err != nil || !found {
		return NodeSettings{}, err
	}
	settings, err := parseNodeConfig(data)
	if err != nil {
		return NodeSettings{}, errors.Join(errNodeConfigInvalid, err)
	}
	return settings, nil
}

var (
	errNodeConfigInvalid = errors.New("node.json is not valid")
	errNodeConfigBusy    = errors.New("another taskto node command is changing the settings")
)

func readStateFile(state *NodeState, name, what string, maxBytes int) ([]byte, bool, error) {
	var file *os.File
	err := winsec.WaitShared(func() (err error) {
		file, err = state.policy().Open(state.Path, name)
		return err
	})
	if notThere(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, int64(maxBytes)+1))
	if err != nil || len(data) > maxBytes {
		return nil, false, fmt.Errorf("%s cannot be read or is too large", what)
	}
	return data, true, nil
}

func saveStateFile(state *NodeState, name string, data []byte) error {
	return winsec.WaitShared(func() error { return state.policy().Replace(state.Path, name, data) })
}

func removeStateFile(state *NodeState, name string) error {
	return winsec.WaitShared(func() error { return state.policy().Remove(state.Path, name) })
}

func loadNodeSettingsLocked(state *NodeState) (NodeSettings, error) { return readNodeConfig(state) }

func LoadNodeSettings(state *NodeState) (NodeSettings, error) {
	return readNodeConfig(state)
}

func SaveNodeSettings(state *NodeState, settings NodeSettings) error {
	data, err := renderNodeConfig(settings)
	if err != nil {
		return err
	}
	return saveStateFile(state, nodeConfigFile, data)
}

func lockNodeConfig(state *NodeState) (func(), error) {
	deadline := time.Now().Add(nodeConfigLockWait)
	for {
		lock, err := state.policy().Lock(state.Path, nodeConfigLockFile)
		if err == nil {
			return func() { _ = lock.Close() }, nil
		}
		held := errors.Is(err, windows.ERROR_SHARING_VIOLATION)
		if !held && !errors.Is(err, winsec.ErrFolderBusy) {
			return nil, err
		}
		if time.Now().After(deadline) {
			if !held {
				return nil, err
			}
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
