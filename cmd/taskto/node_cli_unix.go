//go:build linux || darwin

package main

import (
	"taskto.ai/taskto/internal/nodes"
)

func withNodeCLI(opts nodes.NodeOptions, state *nodes.NodeState) (nodes.NodeOptions, error) {
	settings, err := nodes.LoadNodeCLISettings(state.Root)
	if err != nil {
		return opts, err
	}
	files, err := nodes.LoadNodeFilesSettings(state.Root)
	if err != nil {
		return opts, err
	}
	if opts.WorkDir == "" {
		opts.WorkDir = settings.WorkDir
	}
	if !opts.UnpromptedGiven {
		opts.AllowUnprompted = settings.AllowUnprompted
	}
	config := nodes.NodeCLIConfig{State: state.Path, WorkDir: opts.WorkDir, AllowUnprompted: opts.AllowUnprompted, MaxUpload: files.MaxUpload, MaxStaging: files.MaxStaging}
	opts.CLI = nodes.NewNodeCLIFactory(config)
	opts.Sweep = config.Sweep
	return opts, nil
}
