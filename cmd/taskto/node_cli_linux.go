package main

import (
	"taskto.ai/taskto/internal/nodes"
)

func withNodeCLI(opts nodes.NodeOptions, stateDir func() (string, error)) (nodes.NodeOptions, error) {
	state, err := stateDir()
	if err != nil {
		return opts, err
	}
	settings, err := nodes.LoadNodeCLISettings(state)
	if err != nil {
		return opts, err
	}
	if opts.WorkDir == "" {
		opts.WorkDir = settings.WorkDir
	}
	opts.AllowUnprompted = opts.AllowUnprompted || settings.AllowUnprompted
	opts.CLI = nodes.NewNodeCLIFactory(nodes.NodeCLIConfig{State: state, WorkDir: opts.WorkDir, AllowUnprompted: opts.AllowUnprompted})
	return opts, nil
}
