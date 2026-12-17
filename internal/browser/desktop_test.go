//go:build unix

package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

func shortState(t *testing.T) string {
	t.Helper()
	if os.Getuid() == 0 {
		saved := runningAsRoot
		runningAsRoot = func() bool { return false }
		t.Cleanup(func() { runningAsRoot = saved })
	}
	dir, err := os.MkdirTemp("/tmp", "d")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func fakeDisplay() ([]string, error) {
	return []string{"DISPLAY=:9", "XAUTHORITY=/run/user/1000/gdm/Xauthority"}, nil
}

func asUser(t *testing.T, m *Manager, uid int) {
	t.Helper()
	savedRoot := runningAsRoot
	processUID = func() int { return uid }
	runningAsRoot = func() bool { return uid == 0 }
	t.Cleanup(func() {
		if m != nil {
			m.Close()
		}
		processUID = os.Getuid
		runningAsRoot = savedRoot
	})
}

func desktopFixture(t *testing.T) (*DesktopHost, *Manager) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h := &DesktopHost{State: shortState(t), Chrome: exe, Display: fakeDisplay}
	m := NewManager(Config{Host: h, Tick: time.Hour, StopGrace: time.Second})
	t.Cleanup(m.Close)
	return h, m
}

func bareProcessDescriptors(t *testing.T) launchReport {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := shortState(t)
	cmd := exec.Command(exe, "--user-data-dir="+filepath.Join(dir, "profile"), "--remote-debugging-pipe")
	cmd.Env = []string{}
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "launch-profile.json"))
	if err != nil {
		t.Fatal(err)
	}
	var r launchReport
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func readLaunch(t *testing.T, h *DesktopHost, kind Kind) launchReport {
	t.Helper()
	name := "profile"
	if kind == Testing {
		name = "testing"
	}
	b, err := os.ReadFile(filepath.Join(DesktopPaths(h.State).Root, "launch-"+name+".json"))
	if err != nil {
		t.Fatalf("the %s browser did not start: %v", kind, err)
	}
	var r launchReport
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func addedDescriptors(bare, launched launchReport) []int {
	var added []int
	for i, fd := range launched.Fds {
		if fd != 3 && fd != 4 && !slices.Contains(bare.Files, launched.Files[i]) {
			added = append(added, fd)
		}
	}
	return added
}

func sorted(s []string) []string {
	s = slices.Clone(s)
	slices.Sort(s)
	return s
}

func TestDesktopLaunchModesAreClosed(t *testing.T) {
	t.Setenv("TASKTO_TEST_SENTINEL", "must-not-reach-chrome")
	t.Setenv("TASKTO_TOOLS_TOKEN", "must-not-reach-chrome")
	h, m := desktopFixture(t)
	p := DesktopPaths(h.State)
	size := fmt.Sprintf("--window-size=%d,%d", ScreenWidth, ScreenHeight)
	bare := bareProcessDescriptors(t)
	for _, tc := range []struct {
		kind    Kind
		profile string
		argv    []string
		env     []string
	}{
		{Personal, p.Profile(), []string{"--user-data-dir=" + p.Profile(), "--remote-debugging-pipe", "--no-first-run", "--no-default-browser-check", size, "--window-position=0,0"},
			[]string{"PATH=" + defaultDesktopPath, "HOME=" + p.Home(), "TMPDIR=" + p.Tmp(), "LANG=C.UTF-8", "DISPLAY=:9", "XAUTHORITY=/run/user/1000/gdm/Xauthority"}},
		{Testing, p.Testing(), []string{"--user-data-dir=" + p.Testing(), "--remote-debugging-pipe", "--no-first-run", "--no-default-browser-check", size, "--password-store=basic", "--headless"},
			[]string{"PATH=" + defaultDesktopPath, "HOME=" + p.Home(), "TMPDIR=" + p.Tmp(), "LANG=C.UTF-8"}},
	} {
		t.Run(string(tc.kind), func(t *testing.T) {
			if err := m.Start(context.Background(), acct(1), tc.kind); err != nil {
				t.Fatal(err)
			}
			r := readLaunch(t, h, tc.kind)
			want := append(append(slices.Clone(tc.argv), platformChromeFlags...), "about:blank")
			if !slices.Equal(r.Argv, want) {
				t.Errorf("argv\n got %q\nwant %q", r.Argv, want)
			}
			if !slices.Equal(sorted(r.Env), sorted(tc.env)) {
				t.Errorf("env\n got %q\nwant %q", sorted(r.Env), sorted(tc.env))
			}
			if added := addedDescriptors(bare, r); len(added) > 0 || !slices.Contains(r.Fds, 3) || !slices.Contains(r.Fds, 4) {
				t.Errorf("descriptors %v, added %v: a bare process has %v, and only the two DevTools pipes may be added", r.Fds, added, bare.Fds)
			}
			for _, a := range r.Argv {
				if strings.Contains(a, "no-sandbox") || strings.Contains(a, "remote-debugging-port") {
					t.Errorf("argument %q", a)
				}
			}
		})
	}
}

func TestDesktopHostRefusesRoot(t *testing.T) {
	h, m := desktopFixture(t)
	asUser(t, m, 0)
	for _, kind := range []Kind{Personal, Testing} {
		if err := m.Start(context.Background(), acct(1), kind); !errors.Is(err, ErrRoot) {
			t.Errorf("%s as root: %v", kind, err)
		}
	}
	if _, err := os.Stat(filepath.Join(DesktopPaths(h.State).Root, "methods.log")); err == nil {
		t.Error("a browser was started as root")
	}
}

type recordingHost struct {
	*DesktopHost
	mu    sync.Mutex
	specs []ProcSpec
}

func (h *recordingHost) Start(a cliowner.Account, spec ProcSpec, extra []*os.File) (*exec.Cmd, error) {
	h.mu.Lock()
	h.specs = append(h.specs, spec)
	h.mu.Unlock()
	return h.DesktopHost.Start(a, spec, extra)
}

func TestDesktopHostNeverStartsXvfbOrVNC(t *testing.T) {
	exe, _ := os.Executable()
	h := &recordingHost{DesktopHost: &DesktopHost{State: shortState(t), Chrome: exe, Display: fakeDisplay}}
	m := NewManager(Config{Host: h, Tick: time.Hour})
	t.Cleanup(m.Close)
	ctx := context.Background()
	if err := m.Start(ctx, acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(ctx, acct(1), Testing); err != nil {
		t.Fatal(err)
	}
	want := []ProcSpec{{Program: Chromium, Kind: Personal}, {Program: Chromium, Kind: Testing}}
	got := slices.Clone(h.specs)
	slices.SortFunc(got, func(a, b ProcSpec) int { return strings.Compare(string(a.Kind), string(b.Kind)) })
	if !slices.EqualFunc(got, want, func(a, b ProcSpec) bool {
		return a.Program == b.Program && a.Kind == b.Kind && len(a.NetFlags) == len(b.NetFlags)
	}) {
		t.Fatalf("started %+v, want %+v", got, want)
	}
	if h.Bin(Xvfb) != "" || h.Bin(X11vnc) != "" {
		t.Error("a desktop host has an X server or a VNC server")
	}
	if _, err := m.OpenLive(ctx, acct(1)); !errors.Is(err, ErrNoLiveView) {
		t.Errorf("the live view: %v", err)
	}
}

func TestPersonalNeedsADisplay(t *testing.T) {
	for name, display := range map[string]func() ([]string, error){
		"none":     nil,
		"an error": func() ([]string, error) { return nil, errors.New("no session") },
		"empty":    func() ([]string, error) { return nil, nil },
	} {
		t.Run(name, func(t *testing.T) {
			if name == "empty" && !displayNeedsVariable {
				t.Skip("a macOS session needs no display variable")
			}
			h, m := desktopFixture(t)
			h.Display = display
			ctx := context.Background()
			if m.Available(Personal) || !m.Available(Testing) {
				t.Fatalf("available: personal %v, testing %v", m.Available(Personal), m.Available(Testing))
			}
			if err := m.Start(ctx, acct(1), Personal); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("personal without a display: %v", err)
			}
			if _, err := os.Stat(filepath.Join(DesktopPaths(h.State).Root, "launch-profile.json")); err == nil {
				t.Fatal("the personal browser was started without a display, headless or not")
			}
			if err := m.Start(ctx, acct(1), Testing); err != nil {
				t.Fatalf("the testing browser needs no display: %v", err)
			}
			if err := h.startPersonalDirect(); !errors.Is(err, ErrNoDisplay) {
				t.Fatalf("the host itself: %v", err)
			}
		})
	}
}

func (h *DesktopHost) startPersonalDirect() error {
	_, err := h.Start(acct(1), ProcSpec{Program: Chromium, Kind: Personal}, nil)
	return err
}

func TestDisplayEnvironmentIsClosed(t *testing.T) {
	for _, env := range [][]string{
		{"LD_PRELOAD=/tmp/x.so"},
		{"DISPLAY=:0", "PATH=/tmp"},
		{"DISPLAY="},
		{"DISPLAY"},
		{"DISPLAY=:0\x00x"},
		{"XAUTHORITY=/home/person/.Xauthority"},
		{"XDG_RUNTIME_DIR=/run/user/1000", "XAUTHORITY=/home/person/.Xauthority"},
	} {
		h, _ := desktopFixture(t)
		h.Display = func() ([]string, error) { return env, nil }
		if h.CanShow() {
			t.Errorf("%q accepted", env)
		}
		if err := h.startPersonalDirect(); !errors.Is(err, ErrNoDisplay) {
			t.Errorf("%q: %v", env, err)
		}
	}
	h, _ := desktopFixture(t)
	h.Display = func() ([]string, error) {
		return []string{"WAYLAND_DISPLAY=wayland-0", "XDG_RUNTIME_DIR=/run/user/1000"}, nil
	}
	if !h.CanShow() {
		t.Error("a Wayland session was refused")
	}
}

func TestPreferencesAreRewrittenAtEveryStart(t *testing.T) {
	h, m := desktopFixture(t)
	p := DesktopPaths(h.State)
	prefs := filepath.Join(p.Profile(), "Default", "Preferences")
	ctx := context.Background()
	read := func() map[string]any {
		b, err := os.ReadFile(prefs)
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	check := func(round string) {
		out := read()
		pm := out["profile"].(map[string]any)
		af := out["autofill"].(map[string]any)
		if out["credentials_enable_service"] != false || pm["password_manager_enabled"] != false || af["profile_enabled"] != false || af["credit_card_enabled"] != false {
			t.Errorf("%s: saving of sign-ins is not off: %v", round, out)
		}
		if pm["name"] != "kept" || out["homepage"] != "kept" {
			t.Errorf("%s: other settings were lost: %v", round, out)
		}
	}
	if err := os.MkdirAll(filepath.Dir(prefs), 0o700); err != nil {
		t.Fatal(err)
	}
	enabled := `{"credentials_enable_service":true,"homepage":"kept","profile":{"password_manager_enabled":true,"name":"kept"},"autofill":{"profile_enabled":true,"credit_card_enabled":true}}`
	for _, round := range []string{"first", "second", "third"} {
		if err := os.WriteFile(prefs, []byte(enabled), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := m.Start(ctx, acct(1), Personal); err != nil {
			t.Fatal(err)
		}
		check(round)
		if err := m.Stop(ctx, acct(1), Personal); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range map[string]string{"damaged": "{not json", "empty": "", "null": "null", "trailing": `{"homepage":"gone"} {}`} {
		if err := os.WriteFile(prefs, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := m.Start(ctx, acct(1), Personal); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if out := read(); out["credentials_enable_service"] != false || out["homepage"] != nil {
			t.Errorf("%s preferences were not replaced: %v", name, out)
		}
		_ = m.Stop(ctx, acct(1), Personal)
	}
	if err := os.Remove(prefs); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Profile(), "Cookies"), []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../Cookies", prefs); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(ctx, acct(1), Personal); err == nil {
		t.Error("preferences that are a link were followed")
	}
}

func downloadPaths(t *testing.T, root string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, "methods.log"))
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, line := range strings.Split(string(b), "\n") {
		if params, ok := strings.CutPrefix(line, "Browser.setDownloadBehavior "); ok {
			var v struct {
				Behavior     string `json:"behavior"`
				DownloadPath string `json:"downloadPath"`
			}
			if err := json.Unmarshal([]byte(params), &v); err != nil || v.Behavior != "allow" {
				t.Fatalf("%q: %v", line, err)
			}
			paths = append(paths, v.DownloadPath)
		}
	}
	return paths
}

func TestDownloadsStayPerKind(t *testing.T) {
	h, m := desktopFixture(t)
	p := DesktopPaths(h.State)
	ctx := context.Background()
	var want []string
	for _, kind := range []Kind{Personal, Testing} {
		if err := m.Start(ctx, acct(1), kind); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(p.Root, "downloads", string(kind))
		want = append(want, dir)
		if got := downloadPaths(t, p.Root); !slices.Equal(got, want) {
			t.Fatalf("after starting the %s browser the download folders are %q, want %q", kind, got, want)
		}
		if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v %v", dir, fi, err)
		}
	}
}

func TestDownloadSweepTouchesOnlyEligibleFiles(t *testing.T) {
	h, _ := desktopFixture(t)
	p := DesktopPaths(h.State)
	for _, kind := range []Kind{Personal, Testing} {
		if _, err := h.DownloadDir(kind); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	old := now.Add(-8 * 24 * time.Hour)
	outside := filepath.Join(t.TempDir(), "outside")
	files := map[string]time.Time{
		filepath.Join(p.Root, "downloads", "personal", "old.pdf"):         old,
		filepath.Join(p.Root, "downloads", "personal", "new.pdf"):         now.Add(-24 * time.Hour),
		filepath.Join(p.Root, "downloads", "testing", "old.zip"):          old,
		filepath.Join(p.Root, "downloads", "testing", "edge.zip"):         now.Add(-7*24*time.Hour + time.Minute),
		filepath.Join(p.Root, "downloads", "testing", "exactly.zip"):      now.Add(-7 * 24 * time.Hour),
		filepath.Join(p.Root, "downloads", "testing", "just-over.zip"):    now.Add(-7*24*time.Hour - time.Minute),
		filepath.Join(p.Root, "downloads", "old-in-the-root.txt"):         old,
		filepath.Join(p.Root, "home", "old-elsewhere.txt"):                old,
		filepath.Join(p.Root, "downloads", "personal", "dir", "old.file"): old,
		outside: old,
	}
	for name, at := range files {
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(name, at, at); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(p.Root, "downloads", "personal", "dir")
	if err := os.Chtimes(dir, old, old); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(p.Root, "downloads", "personal", "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(p.Root, "downloads", "personal", "a-link-to-an-old-file")
	if err := os.Symlink("old.pdf", inside); err != nil {
		t.Fatal(err)
	}
	if err := h.SweepDownloads(now); err != nil {
		t.Fatal(err)
	}
	gone := []string{"downloads/personal/old.pdf", "downloads/testing/old.zip", "downloads/testing/just-over.zip"}
	for name := range files {
		rel, err := filepath.Rel(p.Root, name)
		if err != nil || strings.HasPrefix(rel, "..") {
			rel = "outside"
		}
		_, err = os.Lstat(name)
		if slices.Contains(gone, rel) == (err == nil) {
			t.Errorf("%s: removed=%v, want %v", rel, err != nil, slices.Contains(gone, rel))
		}
	}
	for _, l := range []string{link, inside} {
		if _, err := os.Lstat(l); err != nil {
			t.Errorf("a link was removed: %v", err)
		}
	}
}

func TestDesktopPathsRefuseSubstitutedDirectories(t *testing.T) {
	for _, rel := range []string{"browser", "browser/profile", "browser/home", "browser/downloads", "browser/downloads/personal", "browser/profile/Default", "r"} {
		for _, how := range []string{"link", "loose", "file"} {
			t.Run(rel+" "+how, func(t *testing.T) {
				exe, _ := os.Executable()
				state := shortState(t)
				h := &DesktopHost{State: state, Chrome: exe, Display: fakeDisplay}
				m := NewManager(Config{Host: h, Tick: time.Hour})
				t.Cleanup(m.Close)
				target := t.TempDir()
				parts := strings.Split(rel, "/")
				for i := range parts[:len(parts)-1] {
					if err := os.MkdirAll(filepath.Join(append([]string{state}, parts[:i+1]...)...), 0o700); err != nil {
						t.Fatal(err)
					}
				}
				at := filepath.Join(state, rel)
				var err error
				switch how {
				case "link":
					err = os.Symlink(target, at)
				case "loose":
					if err = os.Mkdir(at, 0o700); err == nil {
						err = os.Chmod(at, 0o755)
					}
				case "file":
					if err = os.WriteFile(at, nil, 0o600); err == nil {
						err = os.Chmod(at, 0o700)
					}
				}
				if err != nil {
					t.Fatal(err)
				}
				if err := m.Start(context.Background(), acct(1), Personal); err == nil {
					t.Fatal("a substituted directory was used")
				}
				if _, err := os.Stat(filepath.Join(DesktopPaths(state).Root, "launch-profile.json")); err == nil {
					t.Fatal("Chrome was started")
				}
				if entries, _ := os.ReadDir(target); len(entries) != 0 {
					t.Fatalf("something was written through the link: %v", entries)
				}
			})
		}
	}
}

func TestTestingProfileIsRefusedWhenSubstituted(t *testing.T) {
	h, m := desktopFixture(t)
	p := DesktopPaths(h.State)
	if err := os.MkdirAll(p.Root, 0o700); err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	if err := os.WriteFile(filepath.Join(target, "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p.Testing()); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(context.Background(), acct(1), Testing); err == nil {
		t.Fatal("a linked testing profile was used")
	}
	if _, err := os.Stat(filepath.Join(target, "keep")); err != nil {
		t.Fatalf("the link's target was changed: %v", err)
	}
	if err := h.Clean(acct(1)); err == nil {
		t.Fatal("a linked testing profile was cleaned")
	}
	if _, err := os.Stat(filepath.Join(target, "keep")); err != nil {
		t.Fatalf("the link's target was cleaned: %v", err)
	}
}

func TestADirectoryOfAnotherUserIsRefused(t *testing.T) {
	h, m := desktopFixture(t)
	if err := m.Start(context.Background(), acct(1), Testing); err != nil {
		t.Fatal(err)
	}
	_ = m.Stop(context.Background(), acct(1), Testing)
	asUser(t, m, os.Getuid()+1)
	_, _, err := h.openState(Testing)
	if err == nil || !strings.Contains(err.Error(), "is not a directory of this user") {
		t.Fatalf("a state directory of another user: %v", err)
	}
	if _, err := h.DownloadDir(Personal); err == nil {
		t.Fatal("downloads of another user's directory were used")
	}
}

func TestPrivateDirChecksTheOwner(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	if err := privateDir(root, "a/b"); err != nil {
		t.Fatal(err)
	}
	asUser(t, nil, os.Getuid()+1)
	if err := privateDir(root, "a/b"); err == nil {
		t.Fatal("a directory of another user was accepted")
	}
}

func TestTestingProfileIsThrowaway(t *testing.T) {
	h, m := desktopFixture(t)
	p := DesktopPaths(h.State)
	ctx := context.Background()
	if err := m.Start(ctx, acct(1), Testing); err != nil {
		t.Fatal(err)
	}
	mark := filepath.Join(p.Testing(), "mark")
	if err := os.WriteFile(mark, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Stop(ctx, acct(1), Testing); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.Testing()); err == nil {
		t.Error("the testing profile outlived the browser")
	}
	if err := os.MkdirAll(p.Testing(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mark, []byte("left by a crash"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(ctx, acct(1), Testing); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("the testing profile kept a file")
	}
}

func TestRunDirectoryFallsBackToTheSystemTempDirectory(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	long := filepath.Join(shortState(t), strings.Repeat("d", 80))
	if err := os.MkdirAll(long, 0o700); err != nil {
		t.Fatal(err)
	}
	p := DesktopPaths(long)
	if filepath.Dir(p.Short) != tmp || !strings.HasPrefix(filepath.Base(p.Short), "taskto-") {
		t.Fatalf("the run directory is %s", p.Short)
	}
	if short := DesktopPaths("/tmp/d1234"); short.Short != "/tmp/d1234/r" {
		t.Fatalf("a short state has the run directory %s", short.Short)
	}
	for _, uid := range []int{os.Getuid(), 4242} {
		processUID = func() int { return uid }
		if got, want := filepath.Base(DesktopPaths(long).Short), "taskto-"+strconv.Itoa(uid); got != want {
			t.Fatalf("the run directory of user %d is %s, want %s", uid, got, want)
		}
	}
	processUID = os.Getuid
	exe, _ := os.Executable()
	h := &DesktopHost{State: long, Chrome: exe, Display: fakeDisplay}
	m := NewManager(Config{Host: h, Tick: time.Hour})
	t.Cleanup(m.Close)
	target := t.TempDir()
	if err := os.Symlink(target, p.Short); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(context.Background(), acct(1), Testing); err == nil {
		t.Fatal("a substituted run directory was used")
	}
	if entries, _ := os.ReadDir(target); len(entries) != 0 {
		t.Fatalf("written through the link: %v", entries)
	}
	m.Close()
	if err := os.Remove(p.Short); err != nil {
		t.Fatal(err)
	}
	m = NewManager(Config{Host: h, Tick: time.Hour})
	t.Cleanup(m.Close)
	if err := m.Start(context.Background(), acct(1), Testing); err != nil {
		t.Fatalf("with the fallback directory in place: %v", err)
	}
	if fi, err := os.Stat(p.Short); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("the run directory: %v %v", fi, err)
	}
}

type clock struct {
	mu sync.Mutex
	at time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *clock) set(d time.Duration, from time.Time) {
	c.mu.Lock()
	c.at = from.Add(d)
	c.mu.Unlock()
}

func TestHeadedWindowIdleIsThirtyMinutes(t *testing.T) {
	start := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	c := &clock{at: start}
	exe, _ := os.Executable()
	h := &DesktopHost{State: shortState(t), Chrome: exe, Display: fakeDisplay}
	m := NewManager(Config{Host: h, Tick: time.Hour, Now: c.now})
	t.Cleanup(m.Close)
	ctx := context.Background()
	for _, kind := range []Kind{Personal, Testing} {
		if err := m.Start(ctx, acct(1), kind); err != nil {
			t.Fatal(err)
		}
	}
	running := func() (bool, bool) {
		st, err := m.Status(ctx, acct(1))
		if err != nil {
			t.Fatal(err)
		}
		return st[Personal].Running, st[Testing].Running
	}
	st, _ := m.Status(ctx, acct(1))
	if at := st[Personal].StopsAt; at == nil || !at.Equal(start.Add(30*time.Minute)) {
		t.Fatalf("the personal browser stops at %v", at)
	}
	if at := st[Testing].StopsAt; at == nil || !at.Equal(start.Add(5*time.Minute)) {
		t.Fatalf("the testing browser stops at %v", at)
	}
	c.set(5*time.Minute, start)
	m.sweep(c.now())
	if p, te := running(); !p || te {
		t.Fatalf("after 5 minutes: personal %v, testing %v", p, te)
	}
	c.set(29*time.Minute+59*time.Second, start)
	m.sweep(c.now())
	if p, _ := running(); !p {
		t.Fatal("the headed window stopped before 30 minutes")
	}
	c.set(31*time.Minute, start)
	if _, err := m.Do(ctx, acct(1), Action{Op: OpTabs, Browser: Personal}); err != nil {
		t.Fatal(err)
	}
	c.set(60*time.Minute, start)
	m.sweep(c.now())
	if p, _ := running(); !p {
		t.Fatal("an agent action did not restart the idle time")
	}
	c.set(61*time.Minute, start)
	m.sweep(c.now())
	if p, _ := running(); p {
		t.Fatal("the headed window was not stopped 30 minutes after the last action")
	}
}

func TestOtherHostsKeepTheShortIdleForPersonal(t *testing.T) {
	start := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	c := &clock{at: start}
	m := NewManager(Config{Host: &fakeHost{log: filepath.Join(t.TempDir(), "log")}, Tick: time.Hour, Now: c.now})
	t.Cleanup(m.Close)
	if err := m.Start(context.Background(), acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	c.set(6*time.Minute, start)
	m.sweep(c.now())
	if st, _ := m.Status(context.Background(), acct(1)); st[Personal].Running {
		t.Fatal("a virtual display's browser kept the long idle time")
	}
}

func TestCancelledStartLeavesAUsableBrowser(t *testing.T) {
	h, m := desktopFixture(t)
	root := DesktopPaths(h.State).Root
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	hold := filepath.Join(root, "hold")
	if err := os.WriteFile(hold, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := m.Start(ctx, acct(1), Testing); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled start: %v", err)
	}
	if err := os.Remove(hold); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		st, _ := m.Status(context.Background(), acct(1))
		if st[Testing].Running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the cancelled start left no browser")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := m.Start(context.Background(), acct(1), Testing); err != nil {
		t.Fatal(err)
	}
	if r := readLaunch(t, h, Testing); r.Pid == 0 {
		t.Fatal("no launch")
	}
	b, _ := os.ReadFile(filepath.Join(DesktopPaths(h.State).Root, "methods.log"))
	if strings.Count(string(b), "Browser.getVersion") != 1 {
		t.Fatalf("the browser was started more than once:\n%s", b)
	}
}

func TestTestingPreferencesAreWrittenAndMadeDurable(t *testing.T) {
	h, m := desktopFixture(t)
	var synced []string
	syncFile = func(f *os.File) error {
		if strings.Contains(f.Name(), "/testing/") {
			synced = append(synced, f.Name())
		}
		return f.Sync()
	}
	t.Cleanup(func() { syncFile = func(f *os.File) error { return f.Sync() } })
	if err := m.Start(context.Background(), acct(1), Testing); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(DesktopPaths(h.State).Testing(), "Default", "Preferences"))
	if err != nil {
		t.Fatalf("the testing profile has no preferences: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil || out["credentials_enable_service"] != false {
		t.Fatalf("testing preferences: %s %v", b, err)
	}
	testing := DesktopPaths(h.State).Testing()
	if want := []string{filepath.Join(testing, "Default", "Preferences.tmp"), filepath.Join(testing, "Default")}; !slices.Equal(synced, want) {
		t.Fatalf("synced %q, want the file and then its folder %q", synced, want)
	}
}

func TestValidPreferencesAreNeverChangedOrDropped(t *testing.T) {
	h, m := desktopFixture(t)
	prefs := filepath.Join(DesktopPaths(h.State).Profile(), "Default", "Preferences")
	if err := os.MkdirAll(filepath.Dir(prefs), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(prefs, []byte(`{"big":9007199254740993,"ratio":0.10}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(context.Background(), acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(prefs)
	if !strings.Contains(string(b), `"big":9007199254740993`) || !strings.Contains(string(b), `"ratio":0.10`) {
		t.Fatalf("a number was changed: %s", b)
	}
	_ = m.Stop(context.Background(), acct(1), Personal)
	huge := `{"keep":"` + strings.Repeat("x", maxPreferences) + `"}`
	if err := os.WriteFile(prefs, []byte(huge), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(context.Background(), acct(1), Personal); err == nil {
		t.Fatal("preferences too large to read were replaced")
	}
	if b, _ := os.ReadFile(prefs); string(b) != huge {
		t.Fatalf("the preferences were rewritten (%d bytes)", len(b))
	}
}

func TestADownloadThatChangesWhileSweptIsKept(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	old := time.Now().Add(-8 * 24 * time.Hour)
	write := func(name, body string, at time.Time) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(filepath.Join(dir, name), at, at); err != nil {
			t.Fatal(err)
		}
	}
	seen := func(name string) fs.FileInfo {
		fi, err := root.Lstat(name)
		if err != nil {
			t.Fatal(err)
		}
		return fi
	}
	write("replaced", "old", old)
	was := seen("replaced")
	write("incoming", "new", time.Now())
	if err := os.Rename(filepath.Join(dir, "incoming"), filepath.Join(dir, "replaced")); err != nil {
		t.Fatal(err)
	}
	if err := removeUnchanged(root, "replaced", was); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "replaced")); err != nil || string(b) != "new" {
		t.Fatalf("the replacement was removed: %q %v", b, err)
	}
	write("touched", "old", old)
	was = seen("touched")
	if err := os.Chtimes(filepath.Join(dir, "touched"), time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := removeUnchanged(root, "touched", was); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "touched")); err != nil {
		t.Fatalf("a file written to meanwhile was removed: %v", err)
	}
	write("moved-in", "old", old)
	was = seen("moved-in")
	write("incoming", "new", old)
	if err := os.Rename(filepath.Join(dir, "incoming"), filepath.Join(dir, "moved-in")); err != nil {
		t.Fatal(err)
	}
	if err := removeUnchanged(root, "moved-in", was); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "moved-in")); err != nil || string(b) != "new" {
		t.Fatalf("a different file with the same time was removed: %q %v", b, err)
	}
	write("same", "old", old)
	if err := removeUnchanged(root, "same", seen("same")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "same")); err == nil {
		t.Fatal("an unchanged old download was kept")
	}
}

func TestIdleTimeRunsFromTheEndOfTheAction(t *testing.T) {
	start := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	c := &clock{at: start}
	exe, _ := os.Executable()
	h := &DesktopHost{State: shortState(t), Chrome: exe, Display: fakeDisplay}
	m := NewManager(Config{Host: h, Tick: time.Hour, Now: c.now})
	t.Cleanup(m.Close)
	ctx := context.Background()
	if err := m.Start(ctx, acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	p := DesktopPaths(h.State)
	hold := filepath.Join(p.Root, "hold")
	if err := os.WriteFile(hold, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := m.Do(ctx, acct(1), Action{Op: OpTabs, Browser: Personal})
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if b, _ := os.ReadFile(filepath.Join(p.Root, "methods.log")); strings.Contains(string(b), "Target.getTargets") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the action never reached the browser")
		}
		time.Sleep(2 * time.Millisecond)
	}
	c.set(20*time.Minute, start)
	if err := os.Remove(hold); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	st, _ := m.Status(ctx, acct(1))
	if at, want := st[Personal].StopsAt, c.now().Add(DesktopPersonalIdle); at == nil || !at.Equal(want) {
		t.Fatalf("the personal browser stops at %v, want %v: 30 minutes after the action ended", at, want)
	}
}

func TestPrivateDirToleratesAConcurrentCreate(t *testing.T) {
	for round := 0; round < 20; round++ {
		root, err := os.OpenRoot(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		errs := make(chan error, 16)
		for i := 0; i < cap(errs); i++ {
			go func() { errs <- privateDir(root, "browser/home") }()
		}
		for i := 0; i < cap(errs); i++ {
			if err := <-errs; err != nil {
				t.Fatalf("round %d: %v", round, err)
			}
		}
		_ = root.Close()
	}
}

func TestTheDownloadSweepGoesOnPastAFolderItCannotOpen(t *testing.T) {
	h, _ := desktopFixture(t)
	p := DesktopPaths(h.State)
	for _, kind := range []Kind{Personal, Testing} {
		if _, err := h.DownloadDir(kind); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-8 * 24 * time.Hour)
	stale := filepath.Join(p.Root, "downloads", "testing", "old.zip")
	if err := os.WriteFile(stale, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(p.Root, "downloads", "personal"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := h.SweepDownloads(time.Now()); err == nil {
		t.Fatal("a loose folder was not reported")
	}
	if _, err := os.Lstat(stale); err == nil {
		t.Fatal("the testing folder was left unswept")
	}
}

func TestTheSweepDoesNotRemoveAFileThatIsReplacedBeforeTheRemoval(t *testing.T) {
	h, _ := desktopFixture(t)
	p := DesktopPaths(h.State)
	if _, err := h.DownloadDir(Personal); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(p.Root, "downloads", "personal", "report.pdf")
	old := time.Now().Add(-8 * 24 * time.Hour)
	if err := os.WriteFile(name, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(name, old, old); err != nil {
		t.Fatal(err)
	}
	betweenListingAndRemoval = func(dir *os.Root, entry string) {
		incoming := entry + ".incoming"
		if err := dir.WriteFile(incoming, []byte("new"), 0o600); err != nil {
			t.Error(err)
			return
		}
		if err := dir.Rename(incoming, entry); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { betweenListingAndRemoval = func(*os.Root, string) {} })
	if err := h.SweepDownloads(time.Now()); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(name); err != nil || string(b) != "new" {
		t.Fatalf("the replacement was removed or moved: %q %v", b, err)
	}
	if entries, _ := os.ReadDir(filepath.Dir(name)); len(entries) != 1 {
		t.Fatalf("the folder holds %d entries", len(entries))
	}
}

func TestARegularFileSwappedForALinkToItIsKept(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	old := time.Now().Add(-8 * 24 * time.Hour)
	file := filepath.Join(dir, "report.pdf")
	if err := os.WriteFile(file, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, old, old); err != nil {
		t.Fatal(err)
	}
	seen, err := root.Lstat("report.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Link(file, filepath.Join(dir, "kept")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("kept", file); err != nil {
		t.Fatal(err)
	}
	if err := removeUnchanged(root, "report.pdf", seen); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(file); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the link that replaced the file was removed: %v %v", fi, err)
	}
}

func TestPreferencesThatWouldOutgrowTheReadLimitAreRefusedUntouched(t *testing.T) {
	h, m := desktopFixture(t)
	prefs := filepath.Join(DesktopPaths(h.State).Profile(), "Default", "Preferences")
	if err := os.MkdirAll(filepath.Dir(prefs), 0o700); err != nil {
		t.Fatal(err)
	}
	head, tail := `{"credentials_enable_service":true,"pad":"`, `"}`
	snug := head + strings.Repeat("x", maxPreferences-len(head)-len(tail)-20) + tail
	if err := os.WriteFile(prefs, []byte(snug), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(context.Background(), acct(1), Personal); err == nil {
		t.Fatal("preferences were rewritten into a file that the next start could not read")
	}
	if b, _ := os.ReadFile(prefs); string(b) != snug {
		t.Fatalf("the preferences were changed (%d bytes)", len(b))
	}
}

type endlessReader struct{ served int }

func (r *endlessReader) Read(p []byte) (int, error) {
	if r.served >= 1000 {
		return 0, io.ErrUnexpectedEOF
	}
	r.served += len(p)
	return len(p), nil
}

func TestThePreferencesReadIsBoundedByTheBytesRead(t *testing.T) {
	r := &endlessReader{}
	if _, err := readLimited(r, 10, "p"); err == nil {
		t.Fatal("a file without an end was accepted")
	}
	if r.served > 11 {
		t.Fatalf("%d bytes were read for a limit of 10", r.served)
	}
	if b, err := readLimited(strings.NewReader(strings.Repeat("x", 10)), 10, "p"); err != nil || len(b) != 10 {
		t.Fatalf("a read at the limit: %d %v", len(b), err)
	}
}

func TestChromeIsCheckedAfterTheDisplayIsSet(t *testing.T) {
	prog := filepath.Join(t.TempDir(), "chromium")
	writeProgram(t, prog, "#!/bin/sh\n", 0o755)
	h := &DesktopHost{State: shortState(t), Chrome: prog, Display: func() ([]string, error) {
		if err := os.Chmod(prog, 0o777); err != nil {
			t.Fatal(err)
		}
		return fakeDisplay()
	}}
	if err := h.startPersonalDirect(); err == nil {
		t.Fatal("a Chrome that became writable by others while the display was set up was started")
	}
}

func TestAFileThatLandsAfterTheJudgedOneIsMovedAsideIsKept(t *testing.T) {
	h, _ := desktopFixture(t)
	p := DesktopPaths(h.State)
	if _, err := h.DownloadDir(Personal); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(p.Root, "downloads", "personal")
	old := time.Now().Add(-8 * 24 * time.Hour)
	name := filepath.Join(folder, "report.pdf")
	if err := os.WriteFile(name, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(name, old, old); err != nil {
		t.Fatal(err)
	}
	ran := false
	afterHold = func(dir *os.Root, entry string) {
		ran = true
		if err := dir.WriteFile(entry, []byte("new"), 0o600); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { afterHold = func(*os.Root, string) {} })
	if err := h.SweepDownloads(time.Now()); err != nil {
		t.Fatal(err)
	}
	if !ran {
		t.Fatal("the judged file was not moved aside")
	}
	if b, err := os.ReadFile(name); err != nil || string(b) != "new" {
		t.Fatalf("the file that landed at the name was lost: %q %v", b, err)
	}
	if entries, _ := os.ReadDir(folder); len(entries) != 1 {
		t.Fatalf("the folder holds %d entries", len(entries))
	}
}

func TestTheSweepNeverOverwritesAPersonsFileWithAHeldName(t *testing.T) {
	h, _ := desktopFixture(t)
	p := DesktopPaths(h.State)
	if _, err := h.DownloadDir(Personal); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(p.Root, "downloads", "personal")
	old := time.Now().Add(-8 * 24 * time.Hour)
	if err := os.WriteFile(filepath.Join(folder, "report.pdf"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(folder, "report.pdf"), old, old); err != nil {
		t.Fatal(err)
	}
	for _, other := range []string{"report.pdf.sweeping", ".sweeping"} {
		if err := os.WriteFile(filepath.Join(folder, other), []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.SweepDownloads(time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, other := range []string{"report.pdf.sweeping", ".sweeping"} {
		if b, err := os.ReadFile(filepath.Join(folder, other)); err != nil || string(b) != "keep" {
			t.Errorf("%s was overwritten: %q %v", other, b, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(folder, "report.pdf")); err == nil {
		t.Error("the old download was kept")
	}
}

func TestThePreferencesFileIsReadWithItsLimit(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	if err := os.WriteFile(filepath.Join(dir, "p"), []byte(strings.Repeat("x", 11)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readRegular(root, "p", 10); err == nil {
		t.Fatal("a file over the limit was read in full")
	}
	if b, err := readRegular(root, "p", 11); err != nil || len(b) != 11 {
		t.Fatalf("a file at the limit: %d %v", len(b), err)
	}
}

func TestAFileThatTakesTheNameWhileAReplacementIsPutBackIsNotOverwritten(t *testing.T) {
	h, _ := desktopFixture(t)
	p := DesktopPaths(h.State)
	if _, err := h.DownloadDir(Personal); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(p.Root, "downloads", "personal")
	old := time.Now().Add(-8 * 24 * time.Hour)
	name := filepath.Join(folder, "report.pdf")
	if err := os.WriteFile(name, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(name, old, old); err != nil {
		t.Fatal(err)
	}
	betweenListingAndRemoval = func(dir *os.Root, entry string) {
		if err := dir.WriteFile(entry+".in", []byte("replacement"), 0o600); err != nil {
			t.Error(err)
		}
		if err := dir.Rename(entry+".in", entry); err != nil {
			t.Error(err)
		}
	}
	afterHold = func(dir *os.Root, entry string) {
		if err := dir.WriteFile(entry, []byte("latecomer"), 0o600); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() {
		betweenListingAndRemoval = func(*os.Root, string) {}
		afterHold = func(*os.Root, string) {}
	})
	if err := h.SweepDownloads(time.Now()); err != nil {
		t.Fatal(err)
	}
	betweenListingAndRemoval = func(*os.Root, string) {}
	afterHold = func(*os.Root, string) {}
	if b, _ := os.ReadFile(name); string(b) != "latecomer" {
		t.Fatalf("the file that took the name was overwritten: %q", b)
	}
	if b, err := os.ReadFile(name + ".restored-1"); err != nil || string(b) != "replacement" {
		t.Fatalf("the replacement was not put back beside it: %q %v", b, err)
	}
	if entries, _ := os.ReadDir(folder); len(entries) != 2 {
		t.Fatalf("the folder holds %d entries, want the two files", len(entries))
	}
}
