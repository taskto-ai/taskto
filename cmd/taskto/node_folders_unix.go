//go:build linux || darwin

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"taskto.ai/taskto/internal/nodes"
)

var errFolderUsage = errors.New("usage: taskto node folder add <path> [--write] [--label <name>] | list | remove <id>")

func withNodeFolders(opts nodes.NodeOptions, state *nodes.NodeState) nodes.NodeOptions {
	opts.Folders = nodes.NewFolderSource(state.Root, state.Path)
	return opts
}

func runNodeFolders(args []string, stdout io.Writer, open func() (*nodes.NodeState, error)) error {
	if len(args) == 0 {
		return errFolderUsage
	}
	switch args[0] {
	case "add":
		path, write, label, err := parseFolderAdd(args[1:])
		if err != nil {
			return err
		}
		return withNodeState(open, func(state *nodes.NodeState) error {
			folder, err := nodes.AddNodeFolder(state.Root, state.Path, path, label, write)
			if err != nil {
				return err
			}
			mode := "read-only"
			if folder.Write {
				mode = "read and write"
			}
			_, err = fmt.Fprintf(stdout, "shared %s as %q (%s), id %s: it waits in Settings, Computers, until you share it there with your password\n", folder.Path, folder.Label, mode, folder.ID)
			return err
		})
	case "list":
		if len(args) != 1 {
			return errFolderUsage
		}
		return withNodeState(open, func(state *nodes.NodeState) error {
			folders, err := nodes.ListNodeFolders(state.Root)
			for _, f := range folders {
				mode := "read-only"
				if f.Write {
					mode = "read-write"
				}
				if _, werr := fmt.Fprintf(stdout, "%s\t%s\t%s\t%s\n", f.ID, mode, f.Label, f.Path); werr != nil {
					return werr
				}
			}
			return err
		})
	case "remove":
		if len(args) != 2 {
			return errFolderUsage
		}
		return withNodeState(open, func(state *nodes.NodeState) error { return nodes.RemoveNodeFolder(state.Root, args[1]) })
	}
	return errFolderUsage
}

func parseFolderAdd(args []string) (path string, write bool, label string, err error) {
	flags := flag.NewFlagSet("node folder add", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.BoolVar(&write, "write", false, "")
	flags.StringVar(&label, "label", "", "")
	var rest []string
	for len(args) > 0 {
		if err = flags.Parse(args); err != nil {
			return "", false, "", errFolderUsage
		}
		args = flags.Args()
		if len(args) > 0 {
			rest = append(rest, args[0])
			args = args[1:]
		}
	}
	if len(rest) != 1 {
		return "", false, "", errFolderUsage
	}
	return rest[0], write, label, nil
}

func withNodeState(open func() (*nodes.NodeState, error), run func(*nodes.NodeState) error) error {
	state, err := open()
	if err != nil {
		return err
	}
	defer func() { _ = state.Close() }()
	return run(state)
}

var nodeFoldersOut io.Writer = os.Stdout
