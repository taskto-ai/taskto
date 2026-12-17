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

var resolveHeld = heldPath

func ancestry(dir *os.File) ([]fs.FileInfo, error) {
	held, err := dir.Stat()
	if err != nil {
		return nil, err
	}
	current, err := resolveHeld(dir)
	if err != nil {
		return nil, err
	}
	var chain []fs.FileInfo
	for range maxAncestors {
		info, err := identify(current)
		if err != nil {
			return nil, err
		}
		if len(chain) == 0 && !os.SameFile(info, held) {
			return nil, ErrFailed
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

func identify(path string) (fs.FileInfo, error) {
	f, err := winsec.OpenPlain(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	actual, err := winsec.FinalPathOf(windows.Handle(f.Fd()))
	if err != nil || !strings.EqualFold(strings.TrimPrefix(actual, `\\?\`), path) {
		return nil, ErrFailed
	}
	return f.Stat()
}
