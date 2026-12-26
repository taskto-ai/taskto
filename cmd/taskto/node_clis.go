//go:build linux || darwin || windows

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	"taskto.ai/taskto/internal/nodereport"
	"taskto.ai/taskto/internal/nodes"
)

func runNodeCLIs(args []string, stdout io.Writer, open func() (*nodes.NodeState, error), look func(context.Context, *nodes.NodeState) (nodereport.SignIns, error)) error {
	asJSON := slices.Equal(args, []string{nodereport.Flag})
	if len(args) != 0 && !asJSON {
		return errors.New("usage: taskto node clis [--json]")
	}
	state, err := open()
	if err != nil {
		return err
	}
	defer func() { _ = state.Close() }()
	found, err := look(context.Background(), state)
	if err != nil {
		return err
	}
	if asJSON {
		return nodereport.Write(stdout, found)
	}
	for _, cli := range found.CLIs {
		installed := "not installed"
		if cli.Installed {
			installed = "installed"
		}
		if _, err := fmt.Fprintf(stdout, "%s\t%s\t%s\n", cli.CLI, installed, cli.State); err != nil {
			return err
		}
	}
	return nil
}
