//go:build linux || darwin

package nodes

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestProvisionInstallerGateState(t *testing.T) {
	if unix.Getuid() != 0 || unix.Geteuid() != 0 {
		t.Skip("requires isolated root fixture")
	}
	base, err := os.MkdirTemp("/", "taskto-gate-install-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	metadata := filepath.Join(base, "metadata")
	data := []byte(`{"gate_uid":1234,"gate_gid":1235,"node_uid":1236,"node_gid":1237,"node_home":"/home/test"}`)
	if err := os.WriteFile(metadata, data, 0600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(base, "var", "lib", "taskto", "gate")
	provision := func() error { return provisionInstallerGateStateAt(metadata, target) }
	if err := provision(); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	var s unix.Stat_t
	if err := unix.Stat(target, &s); err != nil {
		t.Fatal(err)
	}
	if s.Uid != 1234 || s.Gid != 1235 || st.Mode().Perm() != 0700 {
		t.Fatalf("wrong state identity or mode: %+v", s)
	}
	credential := filepath.Join(target, "credential")
	if err := os.WriteFile(credential, []byte("kept"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := provision(); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(credential); err != nil || string(b) != "kept" {
		t.Fatalf("state changed: %q %v", b, err)
	}
	if err := os.RemoveAll(target); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err := provision(); err != nil {
		t.Fatalf("partial retry: %v", err)
	}
	groupParent := filepath.Join(base, "setgid-parent")
	if err := os.Mkdir(groupParent, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(groupParent, 0, 1238); err != nil {
		t.Fatal(err)
	}
	if err := unix.Chmod(groupParent, 02755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"fresh", "interrupted"} {
		dir := filepath.Join(groupParent, name)
		if name == "interrupted" {
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
		}
		if err := provisionInstallerGateStateAt(metadata, dir); err != nil {
			t.Fatalf("%s setup under a setgid parent: %v", name, err)
		}
		var got unix.Stat_t
		if err := unix.Stat(dir, &got); err != nil || got.Uid != 1234 || got.Gid != 1235 || got.Mode&07777 != 0700 {
			t.Fatalf("%s state identity or mode: %+v, %v", name, got, err)
		}
	}

	for _, tc := range []struct {
		name  string
		setup func() error
	}{
		{"wrong owner", func() error { return os.Chown(target, 1238, 1235) }},
		{"wrong group", func() error { return os.Chown(target, 1234, 1238) }},
		{"wrong mode", func() error { return os.Chmod(target, 0755) }},
		{"nonempty root directory", func() error {
			if err := os.Chown(target, 0, 0); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(target, "other"), nil, 0600)
		}},
		{"symlink", func() error {
			if err := os.RemoveAll(target); err != nil {
				return err
			}
			return os.Symlink(base, target)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.RemoveAll(target); err != nil {
				t.Fatal(err)
			}
			if err := provision(); err != nil {
				t.Fatal(err)
			}
			if err := tc.setup(); err != nil {
				t.Fatal(err)
			}
			if err := provision(); err == nil {
				t.Fatal("accepted conflicting state")
			}
		})
	}
	if err := os.RemoveAll(filepath.Join(base, "var")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(base, filepath.Join(base, "var")); err != nil {
		t.Fatal(err)
	}
	if err := provision(); err == nil {
		t.Fatal("accepted symlink ancestor")
	}
	if err := os.Remove(filepath.Join(base, "var")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(base, "var"), 0777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(base, "var"), 0777); err != nil {
		t.Fatal(err)
	}
	if err := provision(); err == nil {
		t.Fatal("accepted writable ancestor")
	}
	if err := os.Chmod(filepath.Join(base, "var"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(metadata, 0666); err != nil {
		t.Fatal(err)
	}
	if err := provision(); err == nil {
		t.Fatal("accepted untrusted metadata")
	}
}
