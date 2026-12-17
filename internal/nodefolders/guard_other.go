//go:build !windows

package nodefolders

import (
	"io/fs"
	"os"
	"path/filepath"
)

func isRealPath(path string) bool {
	resolved, err := filepath.EvalSymlinks(path)
	return err == nil && resolved == path
}

func ancestry(path string) ([]fs.FileInfo, error) {
	var chain []fs.FileInfo
	current := path
	for range maxAncestors {
		info, err := os.Stat(current)
		if err != nil {
			return nil, err
		}
		if len(chain) > 0 && os.SameFile(chain[len(chain)-1], info) {
			return chain, nil
		}
		chain = append(chain, info)
		current += string(filepath.Separator) + ".."
	}
	return nil, ErrFailed
}
