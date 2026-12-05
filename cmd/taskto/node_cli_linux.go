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
	if !opts.UnpromptedGiven {
		opts.AllowUnprompted = settings.AllowUnprompted
	}
	config := nodes.NodeCLIConfig{State: state, WorkDir: opts.WorkDir, AllowUnprompted: opts.AllowUnprompted}
	opts.CLI = nodes.NewNodeCLIFactory(config)
	opts.Sweep = config.Sweep
	return opts, nil
}
