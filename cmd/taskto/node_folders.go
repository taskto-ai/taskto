package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"taskto.ai/taskto/internal/nodefolders"
)

var errFolderUsage = errors.New("usage: taskto node folder add <path> [--write] [--label <name>] | list | remove <id>")

type folderStore struct {
	add    func(path, label string, write bool) (nodefolders.Folder, error)
	list   func() ([]nodefolders.Folder, error)
	remove func(id string) error
}

func runFolderCommands(args []string, stdout io.Writer, open func() (folderStore, func() error, error)) error {
	if len(args) == 0 {
		return errFolderUsage
	}
	switch args[0] {
	case "add":
		path, write, label, err := parseFolderAdd(args[1:])
		if err != nil {
			return err
		}
		return withFolderStore(open, func(store folderStore) error {
			folder, err := store.add(path, label, write)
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
		return withFolderStore(open, func(store folderStore) error {
			folders, err := store.list()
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
		return withFolderStore(open, func(store folderStore) error { return store.remove(args[1]) })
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

func withFolderStore(open func() (folderStore, func() error, error), run func(folderStore) error) error {
	store, closeStore, err := open()
	if err != nil {
		return err
	}
	defer func() { _ = closeStore() }()
	return run(store)
}

var nodeFoldersOut io.Writer = os.Stdout
