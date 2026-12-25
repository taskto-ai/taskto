//go:build linux || darwin

package main

import (
	"fmt"
	"os"
	"time"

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
	opts.TunnelGrace = time.Duration(settings.TunnelGrace) * time.Minute
	awake := nodes.NewAwake(!settings.KeepAwakeOff, func(message string) { fmt.Fprintf(os.Stderr, "taskto node: %s\n", message) })
	config := nodes.NodeCLIConfig{State: state.Path, WorkDir: opts.WorkDir, AllowUnprompted: opts.AllowUnprompted, TunnelGrace: opts.TunnelGrace, Awake: awake, MaxUpload: files.MaxUpload, MaxStaging: files.MaxStaging, Paused: nodes.PauseSwitch(state)}
	opts.CLI = nodes.NewNodeCLIFactory(config)
	opts.Sweep, opts.Paused = config.Sweep, config.Paused
	return opts, nil
}
