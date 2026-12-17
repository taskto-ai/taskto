package nodes

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func ownedFixture(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var st unix.Stat_t
	if err = unix.Stat(dir, &st); err != nil {
		t.Fatal(err)
	}
	previousUID, previousGID := installOwnerUID, installOwnerGID
	installOwnerUID, installOwnerGID = st.Uid, st.Gid
	t.Cleanup(func() { installOwnerUID, installOwnerGID = previousUID, previousGID })
	if err = os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func refusedLink(err error) bool {
	return errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR)
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	list, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range list {
		out = append(out, e.Name())
	}
	return out
}

func TestFullSyncReachesTheDiskOfAFileAndADirectory(t *testing.T) {
	dir := ownedFixture(t)
	f, err := os.Create(filepath.Join(dir, "file"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err = fullSync(int(f.Fd())); err != nil {
		t.Fatalf("file: %v", err)
	}
	if err = syncDirectoryPath(dir); err != nil {
		t.Fatalf("directory: %v", err)
	}
	if err = fullSync(-1); !errors.Is(err, unix.EBADF) {
		t.Fatalf("a bad descriptor: %v", err)
	}
}

func TestAnInstalledFileIsReplacedWithoutATemporaryFileLeftBehind(t *testing.T) {
	dir := ownedFixture(t)
	for _, content := range []string{"one", "two"} {
		if err := installRootFile(dir, "program", 0755, strings.NewReader(content)); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, "program"))
	if err != nil || string(data) != "two" {
		t.Fatalf("content %q %v", data, err)
	}
	if got := names(t, dir); len(got) != 1 {
		t.Fatalf("left behind: %v", got)
	}
}

func TestAnInstallThatFailsBeforeTheRenameLeavesTheOldFileAndNoTemporaryFile(t *testing.T) {
	dir := ownedFixture(t)
	if err := installRootFile(dir, "program", 0755, strings.NewReader("old")); err != nil {
		t.Fatal(err)
	}
	sync := fsyncFile
	t.Cleanup(func() { fsyncFile = sync })
	fsyncFile = func(int) error { return unix.EIO }
	if err := installRootFile(dir, "program", 0755, strings.NewReader("new")); !errors.Is(err, unix.EIO) {
		t.Fatalf("error %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "program"))
	if err != nil || string(data) != "old" {
		t.Fatalf("content %q %v", data, err)
	}
	if got := names(t, dir); len(got) != 1 {
		t.Fatalf("left behind: %v", got)
	}
}

func TestAnInstallSyncsTheDirectoryAfterTheRename(t *testing.T) {
	dir := ownedFixture(t)
	var syncs int
	sync := fsyncFile
	t.Cleanup(func() { fsyncFile = sync })
	fsyncFile = func(fd int) error {
		syncs++
		return sync(fd)
	}
	if err := installRootFile(dir, "program", 0755, strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	if syncs != 2 {
		t.Fatalf("syncs %d", syncs)
	}
}

func TestADirectoryNotOwnedByTheInstallOwnerOrWritableByOthersIsRefused(t *testing.T) {
	dir := ownedFixture(t)
	if err := os.Chmod(dir, 0775); err != nil {
		t.Fatal(err)
	}
	if err := installRootFile(dir, "program", 0755, strings.NewReader("x")); !errors.Is(err, errUntrustedInstallPath) {
		t.Fatalf("group writable: %v", err)
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	installOwnerUID++
	if err := installRootFile(dir, "program", 0755, strings.NewReader("x")); !errors.Is(err, errUntrustedInstallPath) {
		t.Fatalf("other owner: %v", err)
	}
}

func TestALinkInAnAncestorIsRefusedAndNothingIsWrittenThroughIt(t *testing.T) {
	dir := ownedFixture(t)
	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := installRootFile(filepath.Join(dir, "link"), "program", 0755, strings.NewReader("x")); !refusedLink(err) {
		t.Fatalf("install: %v", err)
	}
	if got := names(t, target); len(got) != 0 {
		t.Fatalf("written through the link: %v", got)
	}
	if err := removeTree(filepath.Join(dir, "link", "child")); !refusedLink(err) {
		t.Fatalf("remove: %v", err)
	}
}

func TestALinkAsTheLastComponentIsNotFollowedWhenARootFileIsRemoved(t *testing.T) {
	dir := ownedFixture(t)
	outside := filepath.Join(dir, "outside")
	if err := os.WriteFile(outside, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "program")); err != nil {
		t.Fatal(err)
	}
	if _, err := removeRootFile(dir, "program"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(outside); err != nil || string(data) != "keep" {
		t.Fatalf("outside %q %v", data, err)
	}
}

func TestAHardLinkToAnInstalledFileKeepsItsOldContentWhenTheNameIsReplaced(t *testing.T) {
	dir := ownedFixture(t)
	if err := installRootFile(dir, "program", 0755, strings.NewReader("old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(dir, "program"), filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := installRootFile(dir, "program", 0755, strings.NewReader("new")); err != nil {
		t.Fatal(err)
	}
	old, _ := os.ReadFile(filepath.Join(dir, "alias"))
	current, _ := os.ReadFile(filepath.Join(dir, "program"))
	if string(old) != "old" || string(current) != "new" {
		t.Fatalf("alias %q program %q", old, current)
	}
}

func TestRemovingATreeRemovesEveryEntryWithoutFollowingLinks(t *testing.T) {
	dir := ownedFixture(t)
	outside := filepath.Join(dir, "outside")
	if err := os.Mkdir(outside, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "keep"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	tree := filepath.Join(dir, "tree")
	if err := os.MkdirAll(filepath.Join(tree, "a", "b"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "a", "b", "file"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(tree, "a", "link")); err != nil {
		t.Fatal(err)
	}
	if err := removeTree(tree); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(tree); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("tree: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "keep")); err != nil {
		t.Fatalf("followed the link: %v", err)
	}
	if err := removeTree(tree); err != nil {
		t.Fatalf("a missing tree: %v", err)
	}
}

func TestRemovingATreeRefusesAFileInItsPlace(t *testing.T) {
	dir := ownedFixture(t)
	if err := os.WriteFile(filepath.Join(dir, "tree"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := removeTree(filepath.Join(dir, "tree")); !errors.Is(err, errUntrustedInstallPath) {
		t.Fatalf("error %v", err)
	}
}

func TestTheSystemLinksAreResolvedIntoPrivateInTheirOwnPrefixOnly(t *testing.T) {
	for in, want := range map[string]string{
		"/var":                  "/private/var",
		"/var/run/taskto-node":  "/private/var/run/taskto-node",
		"/tmp/x":                "/private/tmp/x",
		"/etc/taskto":           "/private/etc/taskto",
		"/variable/x":           "/variable/x",
		"/Library/Logs":         "/Library/Logs",
		"/private/var/run":      "/private/var/run",
		"/Users/a/var/run":      "/Users/a/var/run",
		"/Library/var/taskto":   "/Library/var/taskto",
		"/tmpfile":              "/tmpfile",
		"/etcetera/taskto/node": "/etcetera/taskto/node",
	} {
		if got := canonicalInstallPath(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

func TestAPathThroughTheSystemLinksOpensOnTheRealDirectory(t *testing.T) {
	fd, err := openDirectoryNoLinks("/var")
	if err != nil {
		t.Fatalf("/var: %v", err)
	}
	_ = unix.Close(fd)
	if _, err = openDirectoryNoLinks("/private/var/../var"); err == nil {
		t.Fatal("a path that is not clean was opened")
	}
}

func TestANoReplaceRenameRefusesAnExistingName(t *testing.T) {
	dir := ownedFixture(t)
	for _, name := range []string{"from", "to"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	fd, err := openDirectoryNoLinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Close(fd) }()
	if err = renameNoReplace(fd, "from", "to"); !errors.Is(err, unix.EEXIST) {
		t.Fatalf("existing: %v", err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "to")); string(data) != "to" {
		t.Fatalf("replaced: %q", data)
	}
	if err = renameNoReplace(fd, "from", "fresh"); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(dir, "fresh")); err != nil {
		t.Fatal(err)
	}
}

func TestAnInstallDirectoryWhoseAccessListLetsAnotherAccountWriteIsRefused(t *testing.T) {
	dir := ownedFixture(t)
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0755); err != nil {
		t.Fatal(err)
	}
	for _, right := range []string{"add_file", "add_subdirectory", "delete_child", "writeattr", "writeextattr", "writesecurity", "chown"} {
		chmodACL(t, sub, "+a", "everyone allow "+right)
		if fd, err := openRootDirectory(sub); !errors.Is(err, errUntrustedInstallPath) {
			if err == nil {
				_ = unix.Close(fd)
			}
			t.Fatalf("%s: %v", right, err)
		}
		chmodACL(t, sub, "-N")
	}
	fd, err := openRootDirectory(sub)
	if err != nil {
		t.Fatalf("a directory with no access list: %v", err)
	}
	_ = unix.Close(fd)
	chmodACL(t, sub, "+a", "everyone deny add_file")
	if fd, err = openRootDirectory(sub); err != nil {
		t.Fatalf("a deny entry: %v", err)
	}
	_ = unix.Close(fd)
}

func TestEveryAncestorOfAnInstallDirectoryIsCheckedForAnAccessList(t *testing.T) {
	previous := pathWritableByACL
	t.Cleanup(func() { pathWritableByACL = previous })
	var asked []string
	flagged := ""
	pathWritableByACL = func(path string) (bool, error) {
		asked = append(asked, path)
		return path == flagged, nil
	}
	if err := ensureRootDirectory("/Library"); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 2 || asked[0] != "/" || asked[1] != "/Library" {
		t.Fatalf("asked %v", asked)
	}
	for _, flagged = range []string{"/", "/Library"} {
		if err := ensureRootDirectory("/Library"); !errors.Is(err, errUntrustedInstallPath) {
			t.Fatalf("%s: %v", flagged, err)
		}
	}
	pathWritableByACL = func(string) (bool, error) { return false, errors.New("unreadable") }
	if err := ensureRootDirectory("/Library"); !errors.Is(err, errUntrustedInstallPath) {
		t.Fatalf("an unreadable list: %v", err)
	}
}

func TestAProgramFileWhoseAccessListLetsAnotherAccountWriteIsRefused(t *testing.T) {
	dir := ownedFixture(t)
	path := filepath.Join(dir, "taskto")
	if err := os.WriteFile(path, []byte("program"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, programMode); err != nil {
		t.Fatal(err)
	}
	if err := checkProgramFile(path); err != nil {
		t.Fatal(err)
	}
	chmodACL(t, path, "+a", "everyone allow write")
	if err := checkProgramFile(path); !errors.Is(err, errUntrustedInstallPath) {
		t.Fatalf("got %v", err)
	}
}
