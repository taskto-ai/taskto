package main

import (
	"context"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/nodefolders"
	"taskto.ai/taskto/internal/nodes"
)

type computerFiles struct{ nodes *nodes.Service }

func computerFilesOf(service *nodes.Service) agenttools.ComputerFiles {
	if service == nil {
		return nil
	}
	return computerFiles{nodes: service}
}

func (c computerFiles) ComputerFolders(ctx context.Context, user, workspace int64) ([]agenttools.ComputerFolder, error) {
	folders, err := c.nodes.ComputerFolders(ctx, user, workspace)
	out := make([]agenttools.ComputerFolder, len(folders))
	for i, f := range folders {
		out[i] = agenttools.ComputerFolder{Computer: f.Computer, ComputerName: f.ComputerName, Folder: f.Folder, Label: f.Label, Write: f.Write, Online: f.Online}
	}
	return out, err
}

func (c computerFiles) FolderAccess(ctx context.Context, user, workspace, node int64, folder string, write bool) (*nodefolders.Client, error) {
	return c.nodes.FolderAccess(ctx, user, workspace, node, folder, write)
}
