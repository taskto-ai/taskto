//go:build linux || darwin

package nodes

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestInstallerMetadataDirectories(t *testing.T) {
	if unix.Getuid() != 0 || unix.Geteuid() != 0 {
		t.Skip("requires isolated root fixture")
	}
	base, err := os.MkdirTemp("/", "taskto-installer-dirs-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	target := filepath.Join(base, "etc", "taskto", "node")
	if err := prepareInstallerMetadataDirectoriesAt(target); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(base, "etc", "taskto"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := prepareInstallerMetadataDirectoriesAt(target); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(base, "etc", "taskto"))
	if err != nil || st.Mode().Perm() != 0700 {
		t.Fatalf("existing directory changed: %v %v", st, err)
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := prepareInstallerMetadataDirectoriesAt(target); err != nil {
		t.Fatalf("partial retry: %v", err)
	}
	for _, tc := range []struct {
		name     string
		makePath func(string) error
	}{
		{"symlink", func(p string) error { return os.Symlink(base, p) }},
		{"file", func(p string) error { return os.WriteFile(p, nil, 0600) }},
		{"writable", func(p string) error {
			if err := os.Mkdir(p, 0755); err != nil {
				return err
			}
			return os.Chmod(p, 0777)
		}},
		{"owner", func(p string) error {
			if err := os.Mkdir(p, 0755); err != nil {
				return err
			}
			return os.Chown(p, 1234, 1234)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(base, tc.name)
			if err := tc.makePath(p); err != nil {
				t.Fatal(err)
			}
			if err := prepareInstallerMetadataDirectoriesAt(filepath.Join(p, "child")); err == nil {
				t.Fatal("accepted untrusted directory")
			}
		})
	}
}
