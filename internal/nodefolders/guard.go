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

func (g *Guard) openState() (*os.File, error) {
	if g.state != nil {
		return g.state.Open(".")
	}
	root, err := os.OpenRoot(g.statePath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.Open(".")
}

var admitPause = func() {}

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
	admitPause()
	if !isRealPath(f.Path) {
		return ErrFolderGone
	}
	if g == nil {
		return nil
	}
	stateDir, err := g.openState()
	if err != nil {
		return ErrFolderGone
	}
	defer func() { _ = stateDir.Close() }()
	state, err := stateDir.Stat()
	if err != nil {
		return ErrFolderGone
	}
	stateChain, err := ancestry(stateDir)
	if err != nil || containsFile(stateChain, opened) {
		return ErrFolderGone
	}
	held, err := root.Open(".")
	if err != nil {
		return ErrFolderGone
	}
	defer func() { _ = held.Close() }()
	folderChain, err := ancestry(held)
	if err != nil || containsFile(folderChain, state) {
		return ErrFolderGone
	}
	return nil
}
