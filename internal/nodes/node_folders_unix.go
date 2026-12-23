//go:build unix

package nodes

import (
	"os"

	"taskto.ai/taskto/internal/nodefolders"
)

func NewFolderSource(state *os.Root, statePath string) nodefolders.Source {
	return folderSource{load: func() (NodeSettings, error) { return LoadNodeSettings(state) }, state: statePath, guard: nodefolders.NewGuard(state, statePath)}
}

func changeNodeSettings(state *os.Root, change func(*NodeSettings) error) error {
	unlock, err := lockNodeConfig(state)
	if err != nil {
		return err
	}
	defer unlock()
	settings, err := loadNodeSettingsLocked(state)
	if err != nil {
		return err
	}
	if err := change(&settings); err != nil {
		return err
	}
	return SaveNodeSettings(state, settings)
}

func AddNodeFolder(state *os.Root, statePath, path, label string, write bool) (nodefolders.Folder, error) {
	var added nodefolders.Folder
	err := changeNodeSettings(state, func(settings *NodeSettings) (err error) {
		added, err = newNodeFolder(settings, nodefolders.NewGuard(state, statePath), statePath, path, label, write)
		return err
	})
	return added, err
}

func RemoveNodeFolder(state *os.Root, id string) error {
	return changeNodeSettings(state, func(settings *NodeSettings) error { return dropNodeFolder(settings, id) })
}

func ListNodeFolders(state *os.Root) ([]nodefolders.Folder, error) {
	settings, err := LoadNodeSettings(state)
	return settings.Folders, err
}
