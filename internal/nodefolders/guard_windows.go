package nodefolders

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/winsec"
)

func isRealPath(path string) bool { return winsec.CheckPlainDir(path) == nil }

func heldPath(dir *os.File) (string, error) {
	path, err := winsec.FinalPathOf(windows.Handle(dir.Fd()))
	if err != nil {
		return "", err
	}
	path = strings.TrimPrefix(path, `\\?\`)
	if len(path) < 3 || path[1] != ':' {
		return "", errors.New("not a local drive path")
	}
	return path, nil
}

func ancestry(dir *os.File) ([]fs.FileInfo, error) {
	current, err := heldPath(dir)
	if err != nil {
		return nil, err
	}
	var chain []fs.FileInfo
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
