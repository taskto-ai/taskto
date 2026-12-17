package nodefolders

import (
	"io/fs"
	"os"
	"path/filepath"

	"taskto.ai/taskto/internal/winsec"
)

func isRealPath(path string) bool { return winsec.CheckPlainDir(path) == nil }

func ancestry(path string) ([]fs.FileInfo, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	var chain []fs.FileInfo
	current := resolved
	for range maxAncestors {
		info, err := os.Stat(current)
		if err != nil {
			return nil, err
		}
		chain = append(chain, info)
		parent := filepath.Dir(current)
		if parent == current {
			return chain, nil
		}
		current = parent
	}
	return nil, ErrFailed
}
