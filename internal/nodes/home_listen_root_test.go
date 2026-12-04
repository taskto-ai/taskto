//go:build unix

package nodes

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestHomeSocketAncestorOwners(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to make a directory of another user; CI runs it in the root job")
	}
	const other = 4321
	base := shortTempDir(t)
	dir := filepath.Join(base, "proxy")
	if err := os.Mkdir(dir, 0o711); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o711); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(base, other, other); err != nil {
		t.Fatal(err)
	}
	if err := checkHomeSocketDir(dir, 0); !errors.Is(err, errHomeSocketDir) {
		t.Errorf("an ancestor of another user: %v", err)
	}
	if err := os.Chmod(base, os.ModeSticky|0o777); err != nil {
		t.Fatal(err)
	}
	if err := checkHomeSocketDir(dir, 0); !errors.Is(err, errHomeSocketDir) {
		t.Errorf("a sticky ancestor of another user: %v", err)
	}
	if err := os.Chown(base, 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := checkHomeSocketDir(dir, 0); err != nil {
		t.Errorf("a sticky ancestor of root's: %v", err)
	}
	if err := os.Chmod(base, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := checkHomeSocketDir(dir, 0); !errors.Is(err, errHomeSocketDir) {
		t.Errorf("a writable ancestor of root's without the sticky bit: %v", err)
	}
	if err := os.Chmod(base, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(dir, other, other); err != nil {
		t.Fatal(err)
	}
	if err := checkHomeSocketDir(dir, 0); !errors.Is(err, errHomeSocketDir) {
		t.Errorf("a directory of another user than the server: %v", err)
	}
	if err := os.Chown(dir, other, other); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(base, other, other); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(base, os.ModeSticky|0o777); err != nil {
		t.Fatal(err)
	}
	if err := checkHomeSocketDir(dir, other); !errors.Is(err, errHomeSocketDir) {
		t.Errorf("a sticky ancestor of the server's own, when the server isn't root: %v", err)
	}
}
