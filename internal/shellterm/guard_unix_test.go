//go:build linux || darwin

package shellterm_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/nodefolders"
	"taskto.ai/taskto/internal/shellterm"
)

func TestTheNodesGuardDecidesWhichFolderAShellStartsIn(t *testing.T) {
	t.Parallel()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	at := func(name string) string { return filepath.Join(base, name) }
	for _, name := range []string{"work", "other", "swapped", "home/state"} {
		if err := os.MkdirAll(at(name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	guard := nodefolders.NewPathGuard(at("home/state"))
	open := func(name string) error {
		folder, err := shellterm.OpenFolder(at(name), func(root *os.Root) error {
			return guard.Admit(root, nodefolders.Folder{Path: at(name)})
		})
		if err == nil {
			_ = folder.Close()
		}
		return err
	}
	if err := errors.Join(open("work"), open("swapped")); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Remove(at("swapped")), os.Symlink(at("other"), at("swapped"))); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"swapped", "home", "home/state", "missing"} {
		if err := open(name); !errors.Is(err, shellterm.ErrFolderGone) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
