package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"taskto.ai/taskto/internal/nodefolders"
	"taskto.ai/taskto/internal/nodereport"
)

var errFolderUsage = errors.New("usage: taskto node folder add <path> [--write] [--label <name>] | list [--json] | remove <id>")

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
		asJSON := isJSONList(args)
		if len(args) != 1 && !asJSON {
			return errFolderUsage
		}
		return withFolderStore(open, func(store folderStore) error {
			folders, err := store.list()
			shown := foldersReport(folders)
			if asJSON {
				if err != nil {
					return err
				}
				return nodereport.Write(stdout, shown)
			}
			for _, f := range shown.Folders {
				if _, werr := fmt.Fprintf(stdout, "%s\t%s\t%s\t%s\n", f.ID, f.Mode, f.Label, f.Path); werr != nil {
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

func isJSONList(args []string) bool { return len(args) == 2 && args[1] == nodereport.Flag }

func foldersReport(folders []nodefolders.Folder) nodereport.Folders {
	report := nodereport.Folders{Folders: make([]nodereport.Folder, len(folders))}
	for i, f := range folders {
		mode := nodereport.ReadOnly
		if f.Write {
			mode = nodereport.ReadWrite
		}
		report.Folders[i] = nodereport.Folder{ID: f.ID, Mode: mode, Label: f.Label, Path: f.Path}
	}
	return report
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
