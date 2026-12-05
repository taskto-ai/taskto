//go:build unix

package nodes

import (
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func socketDir(t *testing.T, mode os.FileMode) string {
	t.Helper()
	dir := filepath.Join(shortTempDir(t), "proxy")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, mode); err != nil {
		t.Fatal(err)
	}
	return dir
}

func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "hl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o711); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return real
}

func TestTheHomeSocketIsMadeWorldWritableInAPrivateDirectoryAndServes(t *testing.T) {
	dir := socketDir(t, 0o711)
	ln, err := ListenHomeSocket(filepath.Join(dir, "home.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	info, err := os.Lstat(filepath.Join(dir, "home.sock"))
	if err != nil || info.Mode().Type() != fs.ModeSocket || info.Mode().Perm() != 0o666 {
		t.Fatalf("socket %v %v", info, err)
	}
	accepted := make(chan struct{})
	go func() {
		c, err := ln.Accept()
		if err == nil {
			_ = c.Close()
		}
		close(accepted)
	}()
	c, err := net.Dial("unix", filepath.Join(dir, "home.sock"))
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	<-accepted
}

func TestTheHomeSocketNeedsItsDirectoryToExistAndAnAbsolutePath(t *testing.T) {
	if _, err := ListenHomeSocket(filepath.Join(shortTempDir(t), "missing", "home.sock")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing directory: %v", err)
	}
	dir := socketDir(t, 0o711)
	for _, path := range []string{"home.sock", "./home.sock", filepath.Join(socketDir(t, 0o711), "..", "x", "home.sock"), dir + "/./home.sock", dir + "//home.sock", dir + "/sub/../home.sock"} {
		if _, err := ListenHomeSocket(path); err == nil {
			t.Errorf("%q was accepted", path)
		}
	}
}

func TestTheHomeSocketRefusesADirectoryThatIsNotTheServersOwnAndPrivate(t *testing.T) {
	for name, mode := range map[string]os.FileMode{"group writable": 0o771, "others writable": 0o717, "not searchable by others": 0o700} {
		t.Run(name, func(t *testing.T) {
			dir := socketDir(t, mode)
			if ln, err := ListenHomeSocket(filepath.Join(dir, "home.sock")); err == nil {
				_ = ln.Close()
				t.Fatal("listened")
			}
			if _, err := os.Lstat(filepath.Join(dir, "home.sock")); err == nil {
				t.Error("a socket was made")
			}
		})
	}
	dir := socketDir(t, 0o711)
	if err := checkHomeSocketDir(dir, os.Geteuid()+1); !errors.Is(err, errHomeSocketDir) {
		t.Errorf("a directory of another user: %v", err)
	}
}

func TestTheHomeSocketRefusesAnAncestorAnotherUserCouldChange(t *testing.T) {
	base, err := filepath.EvalSymlinks(shortTempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "proxy")
	if err := os.Mkdir(dir, 0o711); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(base, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := checkHomeSocketDir(dir, os.Geteuid()); !errors.Is(err, errHomeSocketDir) {
		t.Errorf("a world-writable ancestor: %v", err)
	}
	if err := os.Chmod(base, os.ModeSticky|0o777); err != nil {
		t.Fatal(err)
	}
	err = checkHomeSocketDir(dir, os.Geteuid())
	if os.Geteuid() == 0 && err != nil {
		t.Errorf("a sticky ancestor of root's: %v", err)
	}
	if os.Geteuid() != 0 && !errors.Is(err, errHomeSocketDir) {
		t.Errorf("a sticky ancestor that is not root's: %v", err)
	}
	if err := os.Chmod(base, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := checkHomeSocketDir(dir, os.Geteuid()); err != nil {
		t.Errorf("a private ancestor: %v", err)
	}
}

func TestTheHomeSocketIsNotCreatedOverAFileOrALink(t *testing.T) {
	dir := socketDir(t, 0o711)
	path := filepath.Join(dir, "home.sock")
	if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ListenHomeSocket(path); err == nil {
		t.Fatal("listened over a regular file")
	}
	if data, _ := os.ReadFile(path); string(data) != "keep" {
		t.Error("the file was removed")
	}
	_ = os.Remove(path)
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if _, err := ListenHomeSocket(path); err == nil {
		t.Fatal("listened over a link")
	}
	if data, _ := os.ReadFile(target); string(data) != "keep" {
		t.Error("the link's target was removed")
	}
}

func TestALiveHomeSocketIsNeverReplacedAndADeadOneIs(t *testing.T) {
	dir := socketDir(t, 0o711)
	path := filepath.Join(dir, "home.sock")
	first, err := ListenHomeSocket(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = first.Close() })
	go func() {
		for {
			c, err := first.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	if _, err := ListenHomeSocket(path); !errors.Is(err, ErrHomeSocketInUse) {
		t.Fatalf("a live socket: %v", err)
	}
	first.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = first.Close()
	second, err := ListenHomeSocket(path)
	if err != nil {
		t.Fatalf("a dead socket: %v", err)
	}
	_ = second.Close()
}

func TestTheHomeSocketPathHasNoLinkAndEveryAncestorCanBeSearched(t *testing.T) {
	base := shortTempDir(t)
	real := filepath.Join(base, "real")
	if err := os.MkdirAll(filepath.Join(real, "proxy"), 0o711); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(real, "proxy"), 0o711); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if ln, err := ListenHomeSocket(filepath.Join(link, "proxy", "home.sock")); err == nil {
		_ = ln.Close()
		t.Fatal("a path through a link was accepted")
	}
	if _, err := os.Lstat(filepath.Join(real, "proxy", "home.sock")); err == nil {
		t.Error("a socket was made through the link")
	}
	if err := os.Chmod(base, 0o700); err != nil {
		t.Fatal(err)
	}
	if ln, err := ListenHomeSocket(filepath.Join(real, "proxy", "home.sock")); err == nil {
		_ = ln.Close()
		t.Fatal("an ancestor the relay's user can't search was accepted")
	}
	if err := os.Chmod(base, 0o711); err != nil {
		t.Fatal(err)
	}
	ln, err := ListenHomeSocket(filepath.Join(real, "proxy", "home.sock"))
	if err != nil {
		t.Fatal(err)
	}
	_ = ln.Close()
}

func TestASocketThatCannotBeProbedIsKeptAndReportedNotRemoved(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can connect to any socket")
	}
	dir := socketDir(t, 0o711)
	path := filepath.Join(dir, "home.sock")
	first, err := ListenHomeSocket(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = first.Close() })
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := ListenHomeSocket(path); err == nil || errors.Is(err, ErrHomeSocketInUse) {
		t.Fatalf("a socket that can't be probed: %v", err)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("the socket was removed: %v", err)
	}
}
