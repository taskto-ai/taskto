package nodes

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestGitForWindowsNeedsBothProgramsInOneTrustedRoot(t *testing.T) {
	roots := []string{`C:\one\Git`, `C:\two\Git`}
	trusting := func(trusted ...string) func(string) error {
		return func(path string) error {
			for _, ok := range trusted {
				if path == ok {
					return nil
				}
			}
			return errors.New("refused")
		}
	}
	both := func(root string) []string {
		return []string{filepath.Join(root, "cmd", "git.exe"), filepath.Join(root, "bin", "bash.exe")}
	}
	if err := gitIn(roots, trusting(both(roots[1])...)); err != nil {
		t.Fatal("a trusted second root was not found", err)
	}
	if gitIn(roots, trusting(both(roots[0])[0], both(roots[1])[1])) == nil {
		t.Fatal("git and bash from different roots were accepted")
	}
	if gitIn(roots, trusting(both(roots[0])[0])) == nil {
		t.Fatal("git without bash was accepted")
	}
	if gitIn(nil, trusting()) == nil || gitIn(roots, trusting()) == nil {
		t.Fatal("nothing found was accepted")
	}
}

func TestTheRunnersToolsAreLookedUpWithoutFailingTheRun(t *testing.T) {
	t.Log("git", GitForWindows(), "chrome", WindowsChromeFound(), "window station", WindowsDisplayFound())
}
