//go:build unix

package nodefolders

import (
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func isRealPath(path string) bool {
	resolved, err := filepath.EvalSymlinks(path)
	return err == nil && resolved == path
}

func ancestry(dir *os.File) ([]fs.FileInfo, error) {
	info, err := dir.Stat()
	if err != nil {
		return nil, err
	}
	chain := []fs.FileInfo{info}
	current := dir
	for range maxAncestors {
		fd, err := unix.Openat(int(current.Fd()), "..", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
		if current != dir {
			_ = current.Close()
		}
		if err != nil {
			return nil, err
		}
		current = os.NewFile(uintptr(fd), "..")
		parent, err := current.Stat()
		if err != nil {
			_ = current.Close()
			return nil, err
		}
		if os.SameFile(chain[len(chain)-1], parent) {
			_ = current.Close()
			return chain, nil
		}
		chain = append(chain, parent)
	}
	if current != dir {
		_ = current.Close()
	}
	return nil, ErrFailed
}
