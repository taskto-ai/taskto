//go:build linux || darwin

package main

import (
	"io"

	"taskto.ai/taskto/internal/nodefolders"
	"taskto.ai/taskto/internal/nodes"
)

func withNodeFolders(opts nodes.NodeOptions, state *nodes.NodeState) nodes.NodeOptions {
	opts.Folders = nodes.NewFolderSource(state.Root, state.Path)
	return opts
}

func runNodeFolders(args []string, stdout io.Writer, open func() (*nodes.NodeState, error)) error {
	return runFolderCommands(args, stdout, func() (folderStore, func() error, error) {
		state, err := open()
		if err != nil {
			return folderStore{}, nil, err
		}
		return folderStore{
			add: func(path, label string, write bool) (nodefolders.Folder, error) {
				return nodes.AddNodeFolder(state.Root, state.Path, path, label, write)
			},
			list:   func() ([]nodefolders.Folder, error) { return nodes.ListNodeFolders(state.Root) },
			remove: func(id string) error { return nodes.RemoveNodeFolder(state.Root, id) },
		}, state.Close, nil
	})
}
