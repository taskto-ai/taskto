package nodefolders

import (
	"io/fs"
	"os"
)

const maxAncestors = 256

type Guard struct {
	state     *os.Root
	statePath string
}

func NewGuard(state *os.Root, statePath string) *Guard {
	return &Guard{state: state, statePath: statePath}
}

func NewPathGuard(statePath string) *Guard {
	return &Guard{statePath: statePath}
}

func (g *Guard) stateIdentity() (fs.FileInfo, error) {
	if g.state != nil {
		return g.state.Stat(".")
	}
	root, err := os.OpenRoot(g.statePath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.Stat(".")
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
	if !isRealPath(f.Path) {
		return ErrFolderGone
	}
	if g == nil {
		return nil
	}
	state, err := g.stateIdentity()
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
