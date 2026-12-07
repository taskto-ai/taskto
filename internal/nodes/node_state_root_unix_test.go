//go:build unix

package nodes

import (
	"os"
	"path/filepath"
	"testing"
)

func stateRoot(t *testing.T, dir string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

func swappedSettingsRoot(t *testing.T, file, held, replacement string) *os.Root {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, file), []byte(held), 0o600); err != nil {
		t.Fatal(err)
	}
	root := stateRoot(t, dir)
	if err := os.Rename(dir, dir+".moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, file), []byte(replacement), 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestTheHomeConnectionSettingsAreReadFromTheDirectoryThatWasOpened(t *testing.T) {
	root := swappedSettingsRoot(t, homeConnectionFile, `{"allow_lan":true}`, `{"allow_lan":false}`)
	got, err := loadHomeConnectionSettings(root)
	if err != nil || !got.AllowLAN {
		t.Fatalf("the settings came from the directory at the path: %+v %v", got, err)
	}
}
