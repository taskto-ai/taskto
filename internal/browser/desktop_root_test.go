//go:build unix

package browser

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func swappedStateFixture(t *testing.T) (held *os.Root, state, moved string) {
	t.Helper()
	state = filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	held, err := os.OpenRoot(state)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = held.Close() })
	moved = state + ".moved"
	if err := os.Rename(state, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	return held, state, moved
}

func TestAHostWithAHeldStateIgnoresAFolderSwappedAfterItWasOpened(t *testing.T) {
	held, state, moved := swappedStateFixture(t)
	host := &DesktopHost{State: state, StateRoot: held}
	base, err := host.openBase()
	if err != nil {
		t.Fatal(err)
	}
	base.Close()
	if _, err := os.Stat(filepath.Join(moved, "browser")); err != nil {
		t.Errorf("the held directory was not the one used: %v", err)
	}
	if _, err := os.Stat(filepath.Join(state, "browser")); err == nil {
		t.Error("the directory that took the path's place was used")
	}
}

func TestAHeldStateOfAnotherUserIsRefused(t *testing.T) {
	held, state, _ := swappedStateFixture(t)
	setSeam(t, &processUID, func() int { return os.Getuid() + 1 })
	host := &DesktopHost{State: state, StateRoot: held}
	if _, release, err := host.stateRoot(); err == nil {
		release()
		t.Fatal("a state directory of another user was used")
	}
}

func TestADirectorySwappedBetweenItsCheckAndItsOpenIsRefused(t *testing.T) {
	state := t.TempDir()
	root, err := os.OpenRoot(state)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	if err := os.Mkdir(filepath.Join(state, "browser"), 0o700); err != nil {
		t.Fatal(err)
	}
	setSeam(t, &betweenCheckAndOpen, func(parent *os.Root, rel string) {
		if err := os.Rename(filepath.Join(state, rel), filepath.Join(state, rel+".moved")); err != nil {
			t.Error(err)
		}
		if err := os.Mkdir(filepath.Join(state, rel), 0o700); err != nil {
			t.Error(err)
		}
	})
	if held, err := openHeldPrivate(root, "browser"); err == nil {
		held.Close()
		t.Fatal("a directory that was replaced between its check and its open was used")
	}
}

func TestAFolderMovedAfterTheNodeOpenedItIsNeverHandedToChrome(t *testing.T) {
	held, state, moved := swappedStateFixture(t)
	host := &DesktopHost{State: state, StateRoot: held}
	if err := os.MkdirAll(filepath.Join(moved, "browser", "testing", "Default"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(moved, "browser"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(state, "browser", "testing", "Default"), 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(state, "browser", "testing", "Default", "previous-session")
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if br, _, err := host.prepare(Testing); err == nil {
		br.Close()
		t.Fatal("a browser was prepared in a folder that the path no longer names")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("the folder at the path was changed: %v", err)
	}
	if dir, err := host.DownloadDir(Personal); err == nil {
		t.Errorf("a downloads folder was handed out for a moved state: %s", dir)
	}
}

func TestAFolderMovedWhileTheTestingProfileIsPreparedNeverGetsChrome(t *testing.T) {
	h, m := procHost(t)
	browser := DesktopPaths(h.State).Root
	moved := browser + ".moved"
	marker := filepath.Join(browser, "testing", "Default", "previous-session")
	swapped := false
	setSeam(t, &syncFile, func(f *os.File) error {
		if !swapped && strings.HasSuffix(f.Name(), "Preferences.tmp") {
			swapped = true
			if err := os.Rename(browser, moved); err != nil {
				t.Error(err)
			}
			for _, dir := range []string{filepath.Join(browser, "testing", "Default"), DesktopPaths(h.State).Home(), DesktopPaths(h.State).Tmp()} {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Error(err)
				}
			}
			if err := os.WriteFile(marker, nil, 0o600); err != nil {
				t.Error(err)
			}
		}
		return f.Sync()
	})
	err := m.Start(context.Background(), acct(1), Testing)
	if !swapped {
		t.Fatal("the folder was never moved during preparation")
	}
	if err == nil {
		t.Fatal("Chrome was started on a profile folder that the path no longer names")
	}
	time.Sleep(300 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(browser, "launch-profile.json")); err == nil {
		t.Fatal("Chrome ran")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("the folder at the path was changed: %v", err)
	}
}
