package nodes

import (
	"errors"
	"path/filepath"
	"strings"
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

func TestWindowsUserDoctorLooksForTheChromeThatWasSet(t *testing.T) {
	i, _ := testInstaller(t)
	if err := i.install(); err != nil {
		t.Fatal(err)
	}
	holdKeeper(t, i)
	program, err := i.state.activePath(userProgramName)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{program: "ok chrome\n", filepath.Join(i.state.Path, "missing.exe"): "not-checked chrome\n"} {
		if err := changeNodeSettings(i.state, func(s *NodeSettings) error { return applyNodeSetting(s, "browser.chrome", path, false) }); err != nil {
			t.Fatal(err)
		}
		if out, err := doctorOutput(t, i); err != nil || !strings.Contains(out, want) {
			t.Errorf("with %s, want %q: %v\n%s", path, want, err, out)
		}
	}
}

func TestTheRunnersToolsAreLookedUpWithoutFailingTheRun(t *testing.T) {
	t.Log("git", GitForWindows(), "chrome", WindowsChromeFound(), "window station", WindowsDisplayFound())
}
