package nodes

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func openTestDirectory(t *testing.T, dir string) int {
	t.Helper()
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(fd) })
	return fd
}

func TestADirectoryIsKeptOutOfTimeMachineAndSpotlightAndReadBack(t *testing.T) {
	dir := t.TempDir()
	fd := openTestDirectory(t, dir)
	if err := checkBackupAndIndexExclusion(fd); !errors.Is(err, errBackupExclusion) {
		t.Fatalf("before: %v", err)
	}
	if err := excludeFromBackupAndIndex(fd); err != nil {
		t.Fatal(err)
	}
	if err := checkBackupAndIndexExclusion(fd); err != nil {
		t.Fatalf("after: %v", err)
	}
	if err := excludeFromBackupAndIndex(fd); err != nil {
		t.Fatalf("again: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, spotlightMarkerName)); err != nil {
		t.Fatal(err)
	}
}

func TestTheExclusionIsTheOneTheSystemToolReadsAsExcluded(t *testing.T) {
	dir := t.TempDir()
	if err := excludeFromBackupAndIndex(openTestDirectory(t, dir)); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("/usr/bin/tmutil", "isexcluded", dir).CombinedOutput()
	if err != nil {
		t.Skipf("tmutil: %v", err)
	}
	if !strings.Contains(string(out), "[Excluded]") {
		t.Fatalf("tmutil says %q", out)
	}
}

func TestAMissingMarkerOrAChangedAttributeFailsTheCheck(t *testing.T) {
	dir := t.TempDir()
	fd := openTestDirectory(t, dir)
	if err := excludeFromBackupAndIndex(fd); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, spotlightMarkerName)); err != nil {
		t.Fatal(err)
	}
	if err := checkBackupAndIndexExclusion(fd); !errors.Is(err, errBackupExclusion) {
		t.Fatalf("no marker: %v", err)
	}
	if err := excludeFromBackupAndIndex(fd); err != nil {
		t.Fatal(err)
	}
	if err := unix.Fsetxattr(fd, backupExclusionAttribute, []byte("other"), 0); err != nil {
		t.Fatal(err)
	}
	if err := checkBackupAndIndexExclusion(fd); !errors.Is(err, errBackupExclusion) {
		t.Fatalf("changed: %v", err)
	}
}

func TestAMarkerThatIsALinkFailsTheCheck(t *testing.T) {
	dir := t.TempDir()
	fd := openTestDirectory(t, dir)
	if err := excludeFromBackupAndIndex(fd); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, spotlightMarkerName)
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/dev/null", marker); err != nil {
		t.Fatal(err)
	}
	if err := checkBackupAndIndexExclusion(fd); !errors.Is(err, errBackupExclusion) {
		t.Fatalf("link: %v", err)
	}
	if err := excludeFromBackupAndIndex(fd); err == nil {
		t.Fatal("a marker that is a link was opened")
	}
}

func TestTheExclusionValueIsAWellFormedBinaryPropertyList(t *testing.T) {
	value := backupExclusionValue()
	if len(backupExclusionOwner) != 0x11 || len(value) != 8+3+len(backupExclusionOwner)+1+32 || int(value[len(value)-1]) != 8+3+len(backupExclusionOwner) {
		t.Fatalf("value %q", value)
	}
	file := filepath.Join(t.TempDir(), "value.plist")
	if err := os.WriteFile(file, value, 0600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("/usr/bin/plutil", "-p", file).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != `"`+backupExclusionOwner+`"` {
		t.Fatalf("plutil %q %v", out, err)
	}
}
