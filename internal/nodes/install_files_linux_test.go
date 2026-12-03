package nodes

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func rootFixture(t *testing.T) string {
	t.Helper()
	if os.Getuid() != 0 || os.Geteuid() != 0 {
		t.Skip("requires an isolated root fixture")
	}
	base, err := os.MkdirTemp("/", "taskto-install-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	return base
}

type failingReader struct{ after string }

func (f *failingReader) Read(p []byte) (int, error) {
	if f.after != "" {
		n := copy(p, f.after)
		f.after = f.after[n:]
		return n, nil
	}
	return 0, errors.New("read failed")
}

var restoreSyncDirectoryPath = syncDirectoryPath

func TestARootFileIsWrittenOwnedByRootAndReplacedWithoutATemporaryFile(t *testing.T) {
	dir := rootFixture(t)
	if err := installRootFile(dir, "program", 0755, strings.NewReader("one")); err != nil {
		t.Fatal(err)
	}
	if err := installRootFile(dir, "program", 0755, strings.NewReader("two")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "program")
	var st unix.Stat_t
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "two" || unix.Stat(path, &st) != nil || st.Uid != 0 || st.Gid != 0 || st.Mode&07777 != 0755 {
		t.Fatalf("file %q %v %o %d", data, err, st.Mode, st.Uid)
	}
	if got := entries(t, dir); len(got) != 1 {
		t.Fatalf("left behind: %v", got)
	}
}

func TestARootFileInASetgidDirectoryStillBelongsToRootsGroup(t *testing.T) {
	dir := rootFixture(t)
	if err := os.Chown(dir, 0, 4243); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0755|os.ModeSetgid); err != nil {
		t.Fatal(err)
	}
	if err := installRootFile(dir, "program", 0755, strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	var st unix.Stat_t
	if err := unix.Stat(filepath.Join(dir, "program"), &st); err != nil || st.Uid != 0 || st.Gid != 0 {
		t.Fatalf("owner %d:%d %v", st.Uid, st.Gid, err)
	}
}

func TestAFailedCopyKeepsTheOldFileAndLeavesNoTemporaryFile(t *testing.T) {
	dir := rootFixture(t)
	if err := installRootFile(dir, "program", 0755, strings.NewReader("old")); err != nil {
		t.Fatal(err)
	}
	if err := installRootFile(dir, "program", 0755, &failingReader{after: "partial"}); err == nil {
		t.Fatal("a failed copy succeeded")
	}
	if data, err := os.ReadFile(filepath.Join(dir, "program")); err != nil || string(data) != "old" {
		t.Fatalf("old file: %q %v", data, err)
	}
	if got := entries(t, dir); len(got) != 1 {
		t.Fatalf("left behind: %v", got)
	}
}

func TestARootFileIsNeverPlacedInADirectoryOthersCanWriteOrThroughALink(t *testing.T) {
	base := rootFixture(t)
	open := filepath.Join(base, "open")
	if err := os.Mkdir(open, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0775); err != nil {
		t.Fatal(err)
	}
	if err := installRootFile(open, "program", 0755, strings.NewReader("x")); !errors.Is(err, errUntrustedInstallPath) {
		t.Fatalf("group-writable directory: %v", err)
	}
	if err := os.Chown(open, 4242, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0755); err != nil {
		t.Fatal(err)
	}
	if err := installRootFile(open, "program", 0755, strings.NewReader("x")); !errors.Is(err, errUntrustedInstallPath) {
		t.Fatalf("another owner's directory: %v", err)
	}
	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if err := installRootFile(link, "program", 0755, strings.NewReader("x")); err == nil {
		t.Fatal("a link was followed")
	}
	if got := entries(t, real); len(got) != 0 {
		t.Fatalf("written through the link: %v", got)
	}
}

func TestEnsureRootDirectoryMakesMissingDirectoriesAndRefusesAnUntrustedAncestor(t *testing.T) {
	base := rootFixture(t)
	deep := filepath.Join(base, "a", "b", "c")
	if err := ensureRootDirectory(deep); err != nil {
		t.Fatal(err)
	}
	var st unix.Stat_t
	if err := unix.Stat(deep, &st); err != nil || st.Mode&07777 != 0755 || st.Uid != 0 {
		t.Fatalf("directory: %v %o", err, st.Mode)
	}
	if err := os.Chmod(filepath.Join(base, "a"), 0775); err != nil {
		t.Fatal(err)
	}
	if err := ensureRootDirectory(deep); !errors.Is(err, errUntrustedInstallPath) {
		t.Fatalf("a group-writable ancestor: %v", err)
	}
	for _, bad := range []string{"", "/", "relative", "/a/../b"} {
		if err := ensureRootDirectory(bad); !errors.Is(err, errUntrustedInstallPath) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestRemoveTreeRemovesADirectoryAndNeverFollowsALinkOrRemovesAFile(t *testing.T) {
	base := rootFixture(t)
	target := filepath.Join(base, "target")
	if err := os.MkdirAll(filepath.Join(target, "inner"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "inner", "credential"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := removeTree(link); !errors.Is(err, errUntrustedInstallPath) {
		t.Fatalf("link: %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, "inner", "credential")); err != nil {
		t.Fatalf("the link's target was touched: %v", err)
	}
	file := filepath.Join(base, "file")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := removeTree(file); !errors.Is(err, errUntrustedInstallPath) {
		t.Fatalf("file: %v", err)
	}
	if err := removeTree(target); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("directory kept: %v", err)
	}
	if err := removeTree(target); err != nil {
		t.Fatalf("a missing directory is not an error: %v", err)
	}
}

func TestRemoveRootFileTreatsAMissingFileOrDirectoryAsDoneAndRefusesADirectory(t *testing.T) {
	base := rootFixture(t)
	if removed, err := removeRootFile(filepath.Join(base, "none"), "x"); removed || err != nil {
		t.Fatalf("missing directory: %v %v", removed, err)
	}
	if removed, err := removeRootFile(base, "x"); removed || err != nil {
		t.Fatalf("missing file: %v %v", removed, err)
	}
	if err := os.Mkdir(filepath.Join(base, "d"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := removeRootFile(base, "d"); err == nil {
		t.Fatal("a directory was removed as a file")
	}
	if err := os.WriteFile(filepath.Join(base, "f"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if removed, err := removeRootFile(base, "f"); !removed || err != nil {
		t.Fatalf("file: %v %v", removed, err)
	}
}

func TestADirectorySyncFailureIsReportedEvenWhenTheEntryWasAlreadyGone(t *testing.T) {
	base := rootFixture(t)
	syncDirectoryPath = func(string) error { return unix.EIO }
	defer func() { syncDirectoryPath = restoreSyncDirectoryPath }()
	if _, err := removeRootFile(base, "gone"); !errors.Is(err, unix.EIO) {
		t.Fatalf("removeRootFile: %v", err)
	}
	if err := removeTree(filepath.Join(base, "gone")); !errors.Is(err, unix.EIO) {
		t.Fatalf("removeTree: %v", err)
	}
	if err := os.WriteFile(filepath.Join(base, "f"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := removeRootFile(base, "f"); !errors.Is(err, unix.EIO) {
		t.Fatalf("removeRootFile of a present file: %v", err)
	}
}

func TestARestrictiveUmaskDoesNotMakeAnInstalledDirectoryOrFileUnusable(t *testing.T) {
	base := rootFixture(t)
	old := unix.Umask(0077)
	defer unix.Umask(old)
	deep := filepath.Join(base, "a", "b")
	if err := ensureRootDirectory(deep); err != nil {
		t.Fatal(err)
	}
	if err := installRootFile(deep, "program", 0755, strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]uint32{filepath.Join(base, "a"): 0755, deep: 0755, filepath.Join(deep, "program"): 0755} {
		var st unix.Stat_t
		if err := unix.Stat(path, &st); err != nil || st.Mode&07777 != want {
			t.Errorf("%s: %v %o", path, err, st.Mode)
		}
	}
}

func TestTheKernelMustBeLinux511OrLater(t *testing.T) {
	for release, ok := range map[string]bool{"5.11.0": true, "5.15.0-91-generic": true, "6.8.0-117-generic": true, "10.0": true, "5.10.205": false, "4.19.0": false, "5": false, "": false, "x.y": false} {
		if err := checkKernelRelease(release); (err == nil) != ok {
			t.Errorf("%q: %v", release, err)
		}
	}
}

func TestRemovalsAndPlacementNeverFollowALinkInAnyAncestorDirectory(t *testing.T) {
	base := rootFixture(t)
	real := filepath.Join(base, "real")
	if err := os.MkdirAll(filepath.Join(real, "inner", "state"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(real, "inner"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(real, "inner", "state", "credential"), filepath.Join(real, "inner", "file")} {
		if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(real, filepath.Join(base, "link")); err != nil {
		t.Fatal(err)
	}
	through := filepath.Join(base, "link", "inner")
	if err := removeTree(filepath.Join(through, "state")); err == nil {
		t.Error("a state directory was removed through a link above its parent")
	}
	if _, err := removeRootFile(through, "file"); err == nil {
		t.Error("a file was removed through a link above its directory")
	}
	if err := installRootFile(through, "placed", 0755, strings.NewReader("x")); err == nil {
		t.Error("a file was placed through a link above its directory")
	}
	if err := syncDirectoryPath(through); err == nil {
		t.Error("a directory was synced through a link above it")
	}
	for _, path := range []string{filepath.Join(real, "inner", "state", "credential"), filepath.Join(real, "inner", "file")} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s was removed: %v", path, err)
		}
	}
	if _, err := os.Stat(filepath.Join(real, "inner", "placed")); err == nil {
		t.Error("a file was placed through the link")
	}
}

func TestAStateDirectoryThatIsStillThereAfterItsRemovalIsAnErrorNotADone(t *testing.T) {
	base := rootFixture(t)
	state := filepath.Join(base, "state")
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	removeAll = func(string) error { return nil }
	defer func() { removeAll = os.RemoveAll }()
	if err := removeTree(state); err == nil {
		t.Fatal("a state directory that is still there was reported removed")
	}
}

func TestRemoveTreeOfAStateWhoseParentWasNeverMadeIsDone(t *testing.T) {
	base := rootFixture(t)
	if err := removeTree(filepath.Join(base, "never", "state")); err != nil {
		t.Fatalf("a state directory with no parent: %v", err)
	}
}

func recordFsyncs(t *testing.T, dir string, failing func(call int) error) *[]string {
	t.Helper()
	var seen []string
	fsyncFile = func(fd int) error {
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil {
			t.Fatal(err)
		}
		kind := "file"
		if st.Mode&unix.S_IFMT == unix.S_IFDIR {
			kind = "directory"
		}
		seen = append(seen, kind+" with "+strconv.Itoa(len(entries(t, dir)))+" entries")
		if names := entries(t, dir); len(names) == 1 && names[0] == "program" {
			seen[len(seen)-1] += " after the rename"
		}
		return failing(len(seen))
	}
	t.Cleanup(func() { fsyncFile = unix.Fsync })
	return &seen
}

func TestARootFileIsSyncedBeforeItsRenameAndTheDirectoryAfterIt(t *testing.T) {
	dir := rootFixture(t)
	seen := recordFsyncs(t, dir, func(int) error { return nil })
	if err := installRootFile(dir, "program", 0755, strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	if want := []string{"file with 1 entries", "directory with 1 entries after the rename"}; !slices.Equal(*seen, want) {
		t.Fatalf("syncs %v", *seen)
	}
}

func TestAFailedSyncOfARootFileOrItsDirectoryIsReportedAndLeavesNoTemporaryFile(t *testing.T) {
	for call, name := range []string{"the file", "the directory"} {
		dir := rootFixture(t)
		if err := installRootFile(dir, "program", 0755, strings.NewReader("old")); err != nil {
			t.Fatal(err)
		}
		recordFsyncs(t, dir, func(n int) error {
			if n == call+1 {
				return unix.EIO
			}
			return nil
		})
		err := installRootFile(dir, "program", 0755, strings.NewReader("new"))
		if !errors.Is(err, unix.EIO) {
			t.Errorf("a failed sync of %s: %v", name, err)
		}
		if call == 0 {
			if data, _ := os.ReadFile(filepath.Join(dir, "program")); string(data) != "old" || len(entries(t, dir)) != 1 {
				t.Errorf("after a failed sync of the file: %q %v", data, entries(t, dir))
			}
		}
		fsyncFile = unix.Fsync
	}
}

func TestADirectoryIsMadeWithItsModeAtOnceSoAnInterruptedInstallLeavesNoClosedDirectory(t *testing.T) {
	base := rootFixture(t)
	old := unix.Umask(0077)
	defer unix.Umask(old)
	path := filepath.Join(base, "made")
	if err := makeRootDirectory(path); err != nil {
		t.Fatal(err)
	}
	var st unix.Stat_t
	if err := unix.Stat(path, &st); err != nil || st.Mode&07777 != 0755 {
		t.Fatalf("mode %o %v", st.Mode, err)
	}
	if unix.Umask(0077) != 0077 {
		t.Fatal("the umask was left changed")
	}
}

func TestARetryAfterAFailedSyncOfAParentSyncsThatParentAgain(t *testing.T) {
	base := rootFixture(t)
	target := filepath.Join(base, "a")
	restore := syncDirectoryPath
	defer func() { syncDirectoryPath = restore }()
	syncDirectoryPath = func(string) error { return unix.EIO }
	if err := ensureRootDirectory(target); !errors.Is(err, unix.EIO) {
		t.Fatalf("first run: %v", err)
	}
	var synced []string
	syncDirectoryPath = func(path string) error {
		synced = append(synced, path)
		return restore(path)
	}
	if err := ensureRootDirectory(target); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(synced, base) {
		t.Fatalf("the parent %s was not synced on the retry: %v", base, synced)
	}
}

func TestTheCopyIsOfTheRunningProgramEvenWhenItsFileWasReplacedMeanwhile(t *testing.T) {
	if os.Getenv("TASKTO_RUNNING_PROGRAM_HELPER") == "1" {
		_, _ = io.Copy(io.Discard, os.Stdin)
		file, err := openRunningProgram()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(file)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		os.Stdout.WriteString("HASH=" + hex.EncodeToString(sum[:]) + "\n")
		return
	}
	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	program := filepath.Join(dir, "program")
	if err := os.WriteFile(program, self, 0755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(program, "-test.run=^TestTheCopyIsOfTheRunningProgramEvenWhenItsFileWasReplacedMeanwhile$")
	cmd.Env = []string{"TASKTO_RUNNING_PROGRAM_HELPER=1"}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	replacement := filepath.Join(dir, "replacement")
	if err := os.WriteFile(replacement, []byte("a newer program"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, program); err != nil {
		t.Fatal(err)
	}
	_ = stdin.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("helper: %v %s", err, out.String())
	}
	sum := sha256.Sum256(self)
	if want := "HASH=" + hex.EncodeToString(sum[:]) + "\n"; !strings.Contains(out.String(), want) {
		t.Fatalf("the copy was not of the running program: %q", out.String())
	}
}

func markerPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(rootFixture(t), "sub", "marker")
}

func TestAMarkerIsWrittenByRootAndReadBackExactly(t *testing.T) {
	path := markerPath(t)
	if made, err := readGateMarker(path); made || err != nil {
		t.Fatalf("a marker that was never written: %v %v", made, err)
	}
	if err := writeGateMarker(path); err != nil {
		t.Fatal(err)
	}
	var st unix.Stat_t
	if made, err := readGateMarker(path); !made || err != nil || unix.Stat(path, &st) != nil || st.Uid != 0 || st.Mode&07777 != 0644 || st.Nlink != 1 {
		t.Fatalf("marker %v %v %o %d", made, err, st.Mode, st.Uid)
	}
}

func TestAMarkerThatIsNotRootsRegularSingleNamedExactFileIsRefusedWithoutBeingRead(t *testing.T) {
	path := markerPath(t)
	untrusted := map[string]func() error{
		"owned by another account": func() error { return os.Chown(path, 1000, 0) },
		"writable by its group":    func() error { return os.Chmod(path, 0664) },
		"writable by others":       func() error { return os.Chmod(path, 0646) },
		"a stricter mode":          func() error { return os.Chmod(path, 0600) },
		"text after the content": func() error {
			return os.WriteFile(path, []byte(gateMarkerContent+"more\n"), 0644)
		},
		"one more newline": func() error { return os.WriteFile(path, []byte(gateMarkerContent+"\n"), 0644) },
		"other text":       func() error { return os.WriteFile(path, []byte("taskto\n"), 0644) },
		"a truncated file": func() error { return os.WriteFile(path, []byte(gateMarkerContent[:10]), 0644) },
		"empty":            func() error { return os.WriteFile(path, nil, 0644) },
		"a second name": func() error {
			return os.Link(path, path+".other")
		},
		"a link": func() error {
			return errors.Join(os.Remove(path), os.WriteFile(path+".real", []byte(gateMarkerContent), 0644), os.Symlink(path+".real", path))
		},
		"a directory": func() error { return errors.Join(os.Remove(path), os.Mkdir(path, 0755)) },
		"a pipe with no writer": func() error {
			return errors.Join(os.Remove(path), unix.Mkfifo(path, 0644))
		},
		"a pipe that holds the right bytes": func() error {
			if err := errors.Join(os.Remove(path), unix.Mkfifo(path, 0644)); err != nil {
				return err
			}
			pipe, err := os.OpenFile(path, os.O_RDWR, 0)
			if err != nil {
				return err
			}
			t.Cleanup(func() { _ = pipe.Close() })
			_, err = pipe.WriteString(gateMarkerContent)
			return err
		},
	}
	for name, change := range untrusted {
		_ = os.RemoveAll(filepath.Dir(path))
		if err := writeGateMarker(path); err != nil {
			t.Fatal(err)
		}
		if err := change(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		done := make(chan error, 1)
		go func() {
			made, err := readGateMarker(path)
			if made {
				err = errors.New("read as made")
			}
			done <- err
		}()
		select {
		case err := <-done:
			if !errors.Is(err, errUntrustedMarker) {
				t.Errorf("%s: %v", name, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the reader did not return", name)
		}
	}
}

func TestAMarkerUnderADirectoryThatIsNotRootsOrIsWritableOrReachedThroughALinkIsRefused(t *testing.T) {
	path := markerPath(t)
	dir := filepath.Dir(path)
	for name, change := range map[string]func() error{
		"writable by others": func() error { return os.Chmod(dir, 0777) },
		"writable by group":  func() error { return os.Chmod(dir, 0775) },
		"another owner":      func() error { return os.Chown(dir, 1000, 0) },
	} {
		_ = os.RemoveAll(dir)
		if err := writeGateMarker(path); err != nil {
			t.Fatal(err)
		}
		if err := change(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if made, err := readGateMarker(path); made || !errors.Is(err, errUntrustedInstallPath) {
			t.Errorf("%s: %v %v", name, made, err)
		}
		if err := removeGateMarker(path); !errors.Is(err, errUntrustedInstallPath) {
			t.Errorf("%s: removal %v", name, err)
		}
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("%s: the marker was removed: %v", name, err)
		}
	}
	_ = os.RemoveAll(dir)
	if err := writeGateMarker(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, filepath.Join(filepath.Dir(dir), "linked")); err != nil {
		t.Fatal(err)
	}
	if made, err := readGateMarker(filepath.Join(filepath.Dir(dir), "linked", "marker")); made || err == nil {
		t.Errorf("a marker reached through a link in its directory was read: %v %v", made, err)
	}
}

func TestTheRemovalOfAMarkerChecksItsOwnerAndModeAndNameBeforeUnlinking(t *testing.T) {
	path := markerPath(t)
	for name, change := range map[string]func() error{
		"owned by another account": func() error { return os.Chown(path, 1000, 0) },
		"mode 0666":                func() error { return os.Chmod(path, 0666) },
		"a second name":            func() error { return os.Link(path, path+".other") },
		"a link": func() error {
			return errors.Join(os.Remove(path), os.WriteFile(path+".real", []byte(gateMarkerContent), 0644), os.Symlink(path+".real", path))
		},
		"a directory": func() error { return errors.Join(os.Remove(path), os.Mkdir(path, 0755)) },
	} {
		_ = os.RemoveAll(filepath.Dir(path))
		if err := writeGateMarker(path); err != nil {
			t.Fatal(err)
		}
		if err := change(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := removeGateMarker(path); !errors.Is(err, errUntrustedMarker) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("%s: the entry was unlinked: %v", name, err)
		}
	}
	_ = os.RemoveAll(filepath.Dir(path))
	if err := removeGateMarker(path); err != nil {
		t.Fatalf("a marker of a directory that was never made: %v", err)
	}
	if err := writeGateMarker(path); err != nil {
		t.Fatal(err)
	}
	if err := removeGateMarker(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("the marker is still there: %v", err)
	}
	if err := removeGateMarker(path); err != nil {
		t.Fatalf("a marker that is already gone: %v", err)
	}
}
