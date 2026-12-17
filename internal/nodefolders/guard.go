package nodefolders

import (
	"io/fs"
	"os"
	"path/filepath"
)

const maxAncestors = 256

type Guard struct {
	state     *os.Root
	statePath string
}

func NewGuard(state *os.Root, statePath string) *Guard {
	return &Guard{state: state, statePath: statePath}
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

func containsFile(chain []fs.FileInfo, target fs.FileInfo) bool {
	for _, info := range chain {
		if os.SameFile(info, target) {
			return true
		}
	}
	return false
}

func (g *Guard) Admit(root *os.Root, f Folder) error {
	opened, err := root.Stat(".")
	if err != nil || !opened.IsDir() {
		return ErrFolderGone
	}
	named, err := os.Lstat(f.Path)
	if err != nil || !named.IsDir() || !os.SameFile(named, opened) {
		return ErrFolderGone
	}
	if resolved, err := filepath.EvalSymlinks(f.Path); err != nil || resolved != f.Path {
		return ErrFolderGone
	}
	if g == nil {
		return nil
	}
	state, err := g.state.Stat(".")
	if err != nil {
		return ErrFolderGone
	}
	stateChain, err := ancestry(g.statePath)
	if err != nil || len(stateChain) == 0 || !os.SameFile(stateChain[0], state) {
		return ErrFolderGone
	}
	if containsFile(stateChain, opened) {
		return ErrFolderGone
	}
	folderChain, err := ancestry(f.Path)
	if err != nil || containsFile(folderChain, state) {
		return ErrFolderGone
	}
	return nil
}
