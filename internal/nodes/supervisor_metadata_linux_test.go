package nodes

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSupervisorMetadataFileGuards(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root-owned fixture and ancestors")
	}
	dir, err := os.MkdirTemp("/", "taskto-metadata-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sub := filepath.Join(dir, "config")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(sub, "supervisor.json")
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(validSupervisorMetadata)
	if _, err := readSupervisorMetadataAt(path); err != nil {
		t.Fatal(err)
	}
	reject := func(name string) {
		t.Helper()
		if _, err := readSupervisorMetadataAt(path); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	if err := os.Chmod(sub, 0770); err != nil {
		t.Fatal(err)
	}
	reject("writable ancestor")
	_ = os.Chmod(sub, 0700)
	if err := os.Chmod(path, 0620); err != nil {
		t.Fatal(err)
	}
	reject("writable file")
	_ = os.Chmod(path, 0600)
	if err := os.Chown(path, 1234, 1234); err != nil {
		t.Fatal(err)
	}
	reject("non-root file")
	_ = os.Chown(path, 0, 0)
	if err := os.Chown(sub, 1234, 1234); err != nil {
		t.Fatal(err)
	}
	reject("non-root ancestor")
	_ = os.Chown(sub, 0, 0)
	atLimit := validSupervisorMetadata + strings.Repeat(" ", supervisorMetadataLimit-len(validSupervisorMetadata))
	write(atLimit)
	if _, err := readSupervisorMetadataAt(path); err != nil {
		t.Fatalf("metadata at the size limit: %v", err)
	}
	write(atLimit + " ")
	reject("oversized file")
	target := filepath.Join(sub, "target.json")
	if err := os.WriteFile(target, []byte(validSupervisorMetadata), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	reject("symlink file")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(sub); err != nil {
		t.Fatal(err)
	}
	realDir := filepath.Join(dir, "real")
	if err := os.Mkdir(realDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realDir, "supervisor.json"), []byte(validSupervisorMetadata), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDir, sub); err != nil {
		t.Fatal(err)
	}
	reject("symlink ancestor")
}
