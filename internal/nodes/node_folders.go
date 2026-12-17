package nodes

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"taskto.ai/taskto/internal/nodefolders"
)

var (
	errNodeFoldersShape = errors.New("folders holds a list of at most 16 objects, each with only \"id\", \"label\", \"path\" and \"write\"")
	errFolderOverlap    = errors.New("a shared folder can't hold or sit inside this node's own state, which keeps its credential")
	errFolderMissing    = errors.New("no shared folder has that id")
)

func parseFoldersSection(data []byte) ([]nodefolders.Folder, error) {
	var items []json.RawMessage
	if string(data) == "null" || json.Unmarshal(data, &items) != nil || len(items) > nodefolders.MaxFolders {
		return nil, errNodeFoldersShape
	}
	folders := make([]nodefolders.Folder, 0, len(items))
	for _, raw := range items {
		fields, err := strictObject(raw, errNodeFoldersShape)
		if err != nil {
			return nil, err
		}
		var f nodefolders.Folder
		for name, value := range fields {
			switch name {
			case "id":
				err = json.Unmarshal(value, &f.ID)
			case "label":
				err = json.Unmarshal(value, &f.Label)
			case "path":
				err = json.Unmarshal(value, &f.Path)
			case "write":
				f.Write, err = strictBool(value, errNodeFoldersShape)
			default:
				err = errNodeFoldersShape
			}
			if err != nil {
				return nil, errNodeFoldersShape
			}
		}
		if len(fields) != 4 {
			return nil, errNodeFoldersShape
		}
		if err := f.Check(); err != nil {
			return nil, fmt.Errorf("%w: %w", errNodeFoldersShape, err)
		}
		for _, other := range folders {
			if other.ID == f.ID {
				return nil, errNodeFoldersShape
			}
		}
		folders = append(folders, f)
	}
	return folders, nil
}

func foldersDocument(folders []nodefolders.Folder) []map[string]any {
	out := make([]map[string]any, len(folders))
	for i, f := range folders {
		out[i] = map[string]any{"id": f.ID, "label": f.Label, "path": f.Path, "write": f.Write}
	}
	return out
}

func newNodeFolder(settings *NodeSettings, guard *nodefolders.Guard, state, path, label string, write bool) (nodefolders.Folder, error) {
	if len(settings.Folders) >= nodefolders.MaxFolders {
		return nodefolders.Folder{}, fmt.Errorf("at most %d folders are shared", nodefolders.MaxFolders)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nodefolders.Folder{}, err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nodefolders.Folder{}, err
	}
	info, err := os.Stat(real)
	if err != nil {
		return nodefolders.Folder{}, err
	}
	if !info.IsDir() {
		return nodefolders.Folder{}, errors.New("a shared folder is a folder")
	}
	if label == "" {
		label = filepath.Base(real)
	}
	id, err := nodefolders.NewID()
	if err != nil {
		return nodefolders.Folder{}, err
	}
	folder := nodefolders.Folder{ID: id, Label: label, Path: real, Write: write}
	if err := folder.Check(); err != nil {
		return nodefolders.Folder{}, err
	}
	if nodefolders.Overlaps(real, state) || !admitted(guard, folder) {
		return nodefolders.Folder{}, errFolderOverlap
	}
	for _, other := range settings.Folders {
		if other.Path == real {
			return nodefolders.Folder{}, errors.New("that folder is already shared: remove it first to change how")
		}
		if other.Label == label {
			return nodefolders.Folder{}, errors.New("another shared folder has that label")
		}
	}
	settings.Folders = append(settings.Folders, folder)
	return folder, nil
}

func admitted(guard *nodefolders.Guard, folder nodefolders.Folder) bool {
	root, err := os.OpenRoot(folder.Path)
	if err != nil {
		return false
	}
	defer func() { _ = root.Close() }()
	return guard.Admit(root, folder) == nil
}

func dropNodeFolder(settings *NodeSettings, id string) error {
	index := slices.IndexFunc(settings.Folders, func(f nodefolders.Folder) bool { return f.ID == id })
	if index < 0 {
		return errFolderMissing
	}
	settings.Folders = slices.Delete(settings.Folders, index, index+1)
	return nil
}

type folderSource struct {
	load  func() (NodeSettings, error)
	state string
	guard *nodefolders.Guard
}

func (s folderSource) Guard() *nodefolders.Guard { return s.guard }

func (s folderSource) Folders() ([]nodefolders.Folder, error) {
	settings, err := s.load()
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(settings.Folders, func(f nodefolders.Folder) bool { return nodefolders.Overlaps(f.Path, s.state) }), nil
}
