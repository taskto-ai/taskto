package nodes

import (
	"taskto.ai/taskto/internal/nodefolders"
)

func NewFolderSource(state *NodeState) nodefolders.Source {
	return folderSource{
		load:  func() (NodeSettings, error) { return LoadNodeSettings(state) },
		state: state.Path,
		guard: nodefolders.NewPathGuard(state.Path),
	}
}

func changeNodeSettings(state *NodeState, change func(*NodeSettings) error) error {
	unlock, err := lockNodeConfig(state)
	if err != nil {
		return err
	}
	defer unlock()
	settings, err := readNodeConfig(state)
	if err != nil {
		return err
	}
	if err := change(&settings); err != nil {
		return err
	}
	return SaveNodeSettings(state, settings)
}

func AddNodeFolder(state *NodeState, path, label string, write bool) (nodefolders.Folder, error) {
	var added nodefolders.Folder
	err := changeNodeSettings(state, func(settings *NodeSettings) (err error) {
		added, err = newNodeFolder(settings, nodefolders.NewPathGuard(state.Path), state.Path, path, label, write)
		return err
	})
	return added, err
}

func RemoveNodeFolder(state *NodeState, id string) error {
	return changeNodeSettings(state, func(settings *NodeSettings) error { return dropNodeFolder(settings, id) })
}

func ListNodeFolders(state *NodeState) ([]nodefolders.Folder, error) {
	settings, err := LoadNodeSettings(state)
	return settings.Folders, err
}
