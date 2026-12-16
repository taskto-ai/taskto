//go:build linux || darwin

package nodes

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProvisionSupervisorMetadata(t *testing.T) {
	if os.Getuid() != 0 || os.Geteuid() != 0 {
		t.Skip("requires root-owned isolated fixture")
	}
	dir, err := os.MkdirTemp("/", "taskto-provision-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	home := filepath.Join(dir, "home")
	if err = os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.Chown(home, 102, 103); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(dir, "config")
	if err = os.Mkdir(config, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(config, "supervisor.json")
	selected := supervisorMetadata{100, 101, 102, 103, home}
	if err = provisionSupervisorMetadataAt(path, selected); err != nil {
		t.Fatal(err)
	}
	if got, e := readSupervisorMetadataAt(path); e != nil || got != selected {
		t.Fatalf("read: %v %v", got, e)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("mode: %v %v", info, err)
	}
	if err = provisionSupervisorMetadataAt(path, selected); err != nil {
		t.Fatal(err)
	}
	changed := selected
	changed.GateUID++
	if err = provisionSupervisorMetadataAt(path, changed); err == nil {
		t.Fatal("replaced existing metadata")
	}
	if got, e := readSupervisorMetadataAt(path); e != nil || got != selected {
		t.Fatal("existing metadata changed")
	}
	lossy := selected
	lossy.NodeHome = filepath.Join(dir, "home-\xff")
	if err = os.Mkdir(lossy.NodeHome, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.Chown(lossy.NodeHome, int(lossy.NodeUID), int(lossy.NodeGID)); err != nil {
		t.Fatal(err)
	}
	lossyPath := filepath.Join(config, "lossy.json")
	if err = provisionSupervisorMetadataAt(lossyPath, lossy); err == nil {
		t.Fatal("accepted a lossy home path")
	}
	if _, err = os.Lstat(lossyPath); !os.IsNotExist(err) {
		t.Fatalf("lossy metadata destination: %v", err)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(home, path); err != nil {
		t.Fatal(err)
	}
	if err = provisionSupervisorMetadataAt(path, selected); err == nil {
		t.Fatal("accepted symlink")
	}
	_ = os.Remove(path)
	if err = os.Chmod(config, 0777); err != nil {
		t.Fatal(err)
	}
	if err = provisionSupervisorMetadataAt(path, selected); err == nil {
		t.Fatal("accepted writable directory")
	}
	_ = os.Chmod(config, 0700)
	if err = os.Chown(home, 103, 103); err != nil {
		t.Fatal(err)
	}
	if err = provisionSupervisorMetadataAt(path, selected); err == nil {
		t.Fatal("accepted wrong home owner")
	}
}
