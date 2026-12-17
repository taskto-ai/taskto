package cliworker

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/winsec"
)

func TestWindowsSocketIsPrivateAndSoIsItsFolderEvenInATempFolder(t *testing.T) {
	dir, err := os.MkdirTemp("", "ap")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, ".approve.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	owner, err := winsec.UserSID(windows.GetCurrentProcessToken())
	if err != nil {
		t.Fatal(err)
	}
	policy := winsec.Private{Owner: owner}
	if policy.VerifyPath(path) == nil {
		t.Fatal("a socket made with inherited permissions already looked private: the check proves nothing")
	}
	if err := restrictSocket(path, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path, dir} {
		if err := policy.VerifyPath(p); err != nil {
			t.Fatalf("%s is not private after restricting: %v", p, err)
		}
	}
}

func TestWindowsSocketRefusesWhatIsNotThere(t *testing.T) {
	if restrictSocket(filepath.Join(t.TempDir(), "none.sock"), 0o600) == nil {
		t.Fatal("restricting a socket that does not exist succeeded")
	}
}
