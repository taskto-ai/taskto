package main

import (
	"io"

	"taskto.ai/taskto/internal/nodefolders"
	"taskto.ai/taskto/internal/nodes"
)

func runNodeFolders(args []string, stdout io.Writer, open func() (*nodes.NodeState, error)) error {
	return runFolderCommands(args, stdout, func() (folderStore, func() error, error) {
		state, err := open()
		if err != nil {
			return folderStore{}, nil, err
		}
		return folderStore{
			add: func(path, label string, write bool) (nodefolders.Folder, error) {
				return nodes.AddNodeFolder(state, path, label, write)
			},
			list:   func() ([]nodefolders.Folder, error) { return nodes.ListNodeFolders(state) },
			remove: func(id string) error { return nodes.RemoveNodeFolder(state, id) },
		}, state.Close, nil
	})
}
