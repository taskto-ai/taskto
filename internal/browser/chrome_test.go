//go:build unix

package browser

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func writeProgram(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func resolved(t *testing.T, path string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestChromeLookupRefusesUntrustedPaths(t *testing.T) {
	chromeAppPaths = nil
	t.Cleanup(func() {
		chromeAppPaths = []string{"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "/Applications/Chromium.app/Contents/MacOS/Chromium"}
	})
	base := resolved(t, t.TempDir())
	other := resolved(t, t.TempDir())
	t.Chdir(other)

	good := filepath.Join(base, "bin", "google-chrome")
	writeProgram(t, good, "#!/bin/sh\n", 0o755)
	if got, err := FindChrome("", filepath.Join(base, "bin")); err != nil || got != good {
		t.Fatalf("a trusted Chrome on the path: %q, %v", got, err)
	}
	if got, err := FindChrome(good, ""); err != nil || got != good {
		t.Fatalf("a trusted Chrome named by --chrome: %q, %v", got, err)
	}

	writeProgram(t, filepath.Join(other, "bin", "chromium"), "#!/bin/sh\n", 0o755)
	t.Run("relative", func(t *testing.T) {
		for _, explicit := range []string{"google-chrome", "bin/chromium", "./bin/chromium"} {
			if got, err := FindChrome(explicit, ""); err == nil {
				t.Errorf("a relative --chrome %q was accepted as %q", explicit, got)
			}
		}
		for _, path := range []string{"bin", ".", "", "bin:" + filepath.Join(base, "missing")} {
			if got, err := FindChrome("", path); !errors.Is(err, ErrNoChrome) {
				t.Errorf("PATH %q found %q, %v", path, got, err)
			}
		}
	})
	t.Run("under the working directory", func(t *testing.T) {
		if _, err := FindChrome("", filepath.Join(other, "bin")); !errors.Is(err, ErrNoChrome) {
			t.Errorf("a Chrome under the working directory was found by PATH: %v", err)
		}
		if _, err := FindChrome(filepath.Join(other, "bin", "chromium"), ""); err == nil || !strings.Contains(err.Error(), "working directory") {
			t.Errorf("a Chrome under the working directory was accepted as --chrome, or refused for another reason: %v", err)
		}
	})
	t.Run("a link into the working directory", func(t *testing.T) {
		link := filepath.Join(base, "inward", "chromium")
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(other, "bin", "chromium"), link); err != nil {
			t.Fatal(err)
		}
		if _, err := FindChrome("", filepath.Dir(link)); !errors.Is(err, ErrNoChrome) {
			t.Errorf("a link into the working directory was found by PATH: %v", err)
		}
		if _, err := FindChrome(link, ""); err == nil {
			t.Error("a link into the working directory was accepted as --chrome")
		}
	})
	t.Run("another user's program by the process's identity", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root's files are trusted")
		}
		asUser(t, nil, os.Getuid()+1)
		if _, err := FindChrome(good, ""); err == nil {
			t.Error("a program that belongs to another user was accepted")
		}
	})
	t.Run("writable by others", func(t *testing.T) {
		for _, mode := range []os.FileMode{0o775, 0o757, 0o777} {
			bad := filepath.Join(base, "loose", "chromium")
			writeProgram(t, bad, "#!/bin/sh\n", mode)
			if _, err := FindChrome("", filepath.Dir(bad)); !errors.Is(err, ErrNoChrome) {
				t.Errorf("mode %o: found by PATH: %v", mode, err)
			}
			if _, err := FindChrome(bad, ""); err == nil {
				t.Errorf("mode %o: accepted as --chrome", mode)
			}
		}
	})
	t.Run("a link to an untrusted file", func(t *testing.T) {
		target := filepath.Join(base, "target", "real-chrome")
		writeProgram(t, target, "#!/bin/sh\n", 0o777)
		link := filepath.Join(base, "links", "chromium")
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		if _, err := FindChrome("", filepath.Dir(link)); !errors.Is(err, ErrNoChrome) {
			t.Errorf("a link to a writable program: %v", err)
		}
	})
	t.Run("not a program", func(t *testing.T) {
		writeProgram(t, filepath.Join(base, "plain", "chromium"), "text", 0o644)
		if err := os.MkdirAll(filepath.Join(base, "dir", "chromium"), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, dir := range []string{"plain", "dir"} {
			if _, err := FindChrome("", filepath.Join(base, dir)); !errors.Is(err, ErrNoChrome) {
				t.Errorf("%s: %v", dir, err)
			}
		}
	})
	t.Run("another user's program", func(t *testing.T) {
		if os.Getuid() != 0 {
			t.Skip("changing an owner needs root")
		}
		foreign := filepath.Join(base, "foreign", "chromium")
		writeProgram(t, foreign, "#!/bin/sh\n", 0o755)
		if err := os.Chown(foreign, 65534, 65534); err != nil {
			t.Fatal(err)
		}
		if _, err := FindChrome(foreign, ""); err == nil {
			t.Error("a program of another user was accepted")
		}
	})
	t.Run("names are tried in order and the application path last", func(t *testing.T) {
		app := filepath.Join(base, "app", "Chrome")
		writeProgram(t, app, "#!/bin/sh\n", 0o755)
		chromeAppPaths = []string{app}
		if got, err := FindChrome("", ""); err != nil || got != app {
			t.Errorf("the application path: %q, %v", got, err)
		}
	})
}

func TestVersionProbeInheritsNothing(t *testing.T) {
	t.Setenv("TASKTO_TEST_SENTINEL", "secret-value")
	t.Setenv("HOME", "/home/someone")
	dir := resolved(t, t.TempDir())
	report := filepath.Join(dir, "report")
	bin := filepath.Join(dir, "bin", "chromium")
	writeProgram(t, bin, "#!/bin/sh\n{ env; echo FDS:; ls /dev/fd; echo CWD:$(pwd); } > '"+report+"'\necho 'Chromium 9.8.7.6'\n", 0o755)
	t.Chdir(t.TempDir())

	got, err := ChromeVersion(bin, "/usr/bin:/bin")
	if err != nil || got != "Chromium 9.8.7.6" {
		t.Fatalf("version %q, %v", got, err)
	}
	b, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	env, rest, _ := strings.Cut(string(b), "FDS:\n")
	fds, cwd, _ := strings.Cut(rest, "CWD:")
	for _, line := range strings.Split(strings.TrimSpace(env), "\n") {
		name, _, _ := strings.Cut(line, "=")
		if !slices.Contains([]string{"PATH", "LANG", "PWD", "SHLVL", "_", "OLDPWD"}, name) {
			t.Errorf("the probe inherited %q", line)
		}
	}
	baseline := exec.Command(bin, "--version")
	baseline.Env = []string{"PATH=/usr/bin:/bin"}
	baseline.Stdout = &bytes.Buffer{}
	if err := baseline.Run(); err != nil {
		t.Fatal(err)
	}
	b2, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	_, rest2, _ := strings.Cut(string(b2), "FDS:\n")
	fds2, _, _ := strings.Cut(rest2, "CWD:")
	if !slices.Equal(strings.Fields(fds), strings.Fields(fds2)) {
		t.Errorf("the probe's descriptors %v are not those of a bare process %v", strings.Fields(fds), strings.Fields(fds2))
	}
	if strings.TrimSpace(cwd) != "/" {
		t.Errorf("the probe ran in %q", strings.TrimSpace(cwd))
	}
}

func TestVersionProbeIsBounded(t *testing.T) {
	if versionTimeout != 5*time.Second {
		t.Fatalf("the deadline is %v", versionTimeout)
	}
	versionTimeout = 200 * time.Millisecond
	t.Cleanup(func() { versionTimeout = 5 * time.Second })
	dir := resolved(t, t.TempDir())
	slow := filepath.Join(dir, "slow")
	writeProgram(t, slow, "#!/bin/sh\nsleep 30\n", 0o755)
	start := time.Now()
	if _, err := ChromeVersion(slow, "/usr/bin:/bin"); err == nil {
		t.Fatal("a probe that never answers succeeded")
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("the probe took %v", time.Since(start))
	}
	versionTimeout = 5 * time.Second
	long := filepath.Join(dir, "long")
	writeProgram(t, long, "#!/bin/sh\nawk 'BEGIN{for(i=0;i<5000;i++)printf \"x\"}'\n", 0o755)
	got, err := ChromeVersion(long, "/usr/bin:/bin")
	if err != nil || len(got) != versionLimit {
		t.Fatalf("a long answer: %d bytes, %v", len(got), err)
	}
}

func TestChromeLookupResolvesTheWorkingDirectoryAlias(t *testing.T) {
	base := resolved(t, t.TempDir())
	real := filepath.Join(base, "real")
	alias := filepath.Join(base, "alias")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, alias); err != nil {
		t.Fatal(err)
	}
	prog := filepath.Join(real, "chromium")
	writeProgram(t, prog, "#!/bin/sh\n", 0o755)
	t.Chdir(alias)
	if got, err := FindChrome(prog, ""); err == nil {
		t.Fatalf("a program in the working directory, reached through its alias, was accepted: %q", got)
	}
}

func TestChromeIsCheckedAgainWhereItIsUsed(t *testing.T) {
	base := resolved(t, t.TempDir())
	t.Chdir(resolved(t, t.TempDir()))
	loose := filepath.Join(base, "loose")
	writeProgram(t, loose, "#!/bin/sh\n", 0o777)
	for _, bin := range []string{loose, "chromium", ""} {
		if v, err := ChromeVersion(bin, base); err == nil {
			t.Errorf("a version was asked of %q: %q", bin, v)
		}
		h := &DesktopHost{State: shortState(t), Chrome: bin, Display: fakeDisplay}
		if _, err := h.Start(acct(1), ProcSpec{Program: Chromium, Kind: Testing}, nil); err == nil {
			t.Errorf("%q was started", bin)
		}
	}
}

func childPid(t *testing.T, file string) int {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		b, err := os.ReadFile(file)
		if pid, perr := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && perr == nil {
			return pid
		}
		if time.Now().After(deadline) {
			t.Fatal("the probe's child never reported")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestVersionProbeTimeoutKillsItsChildren(t *testing.T) {
	versionTimeout = 500 * time.Millisecond
	t.Cleanup(func() { versionTimeout = 5 * time.Second })
	dir := resolved(t, t.TempDir())
	pidFile := filepath.Join(dir, "child.pid")
	bin := filepath.Join(dir, "launcher")
	writeProgram(t, bin, "#!/bin/sh\nsleep 300 &\necho $! > '"+pidFile+"'\nwait\n", 0o755)
	if _, err := ChromeVersion(bin, "/usr/bin:/bin"); err == nil {
		t.Fatal("a probe that never answers succeeded")
	}
	child := childPid(t, pidFile)
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
	if !waitDead(t, child) {
		t.Fatal("the probe's child outlived its timeout")
	}
}

func TestVersionProbeKillsAChildThatHoldsItsOutput(t *testing.T) {
	dir := resolved(t, t.TempDir())
	pidFile := filepath.Join(dir, "child.pid")
	bin := filepath.Join(dir, "launcher")
	writeProgram(t, bin, "#!/bin/sh\nsleep 300 &\necho $! > '"+pidFile+"'\nexit 0\n", 0o755)
	if _, err := ChromeVersion(bin, "/usr/bin:/bin"); err == nil {
		t.Fatal("a probe whose child holds its output succeeded")
	}
	child := childPid(t, pidFile)
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
	if !waitDead(t, child) {
		t.Fatal("the probe's child outlived the probe")
	}
}

func TestVersionProbeKillsAChildThatHoldsItsOutputAfterAFailure(t *testing.T) {
	dir := resolved(t, t.TempDir())
	pidFile := filepath.Join(dir, "child.pid")
	bin := filepath.Join(dir, "launcher")
	writeProgram(t, bin, "#!/bin/sh\nsleep 300 &\necho $! > '"+pidFile+"'\nexit 3\n", 0o755)
	if _, err := ChromeVersion(bin, "/usr/bin:/bin"); err == nil {
		t.Fatal("a probe that failed succeeded")
	}
	child := childPid(t, pidFile)
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
	if !waitDead(t, child) {
		t.Fatal("the probe's child outlived a failed probe")
	}
}

func TestChromeSearchSaysWhyACandidateWasRefused(t *testing.T) {
	chromeAppPaths = nil
	t.Cleanup(func() {
		chromeAppPaths = []string{"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "/Applications/Chromium.app/Contents/MacOS/Chromium"}
	})
	base := resolved(t, t.TempDir())
	t.Chdir(resolved(t, t.TempDir()))

	if _, err := FindChrome("", filepath.Join(base, "missing")); !errors.Is(err, ErrNoChrome) || err.Error() != ErrNoChrome.Error() {
		t.Errorf("nothing there: %v", err)
	}

	writable := filepath.Join(base, "writable", "chromium")
	writeProgram(t, writable, "#!/bin/sh\n", 0o775)
	_, err := FindChrome("", filepath.Join(base, "writable"))
	if !errors.Is(err, ErrNoChrome) || !strings.Contains(err.Error(), writable) || !strings.Contains(err.Error(), "can be changed by other users") {
		t.Errorf("a program others can change: %v", err)
	}

	if os.Getuid() != 0 {
		hidden := filepath.Join(base, "hidden")
		writeProgram(t, filepath.Join(hidden, "chromium"), "#!/bin/sh\n", 0o755)
		if err := os.Chmod(hidden, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(hidden, 0o755) })
		_, err := FindChrome("", hidden)
		if !errors.Is(err, ErrNoChrome) || !errors.Is(err, fs.ErrPermission) {
			t.Errorf("a folder this user can't read: %v", err)
		}
	}

	good := filepath.Join(base, "good", "google-chrome")
	writeProgram(t, good, "#!/bin/sh\n", 0o755)
	if got, err := FindChrome("", filepath.Join(base, "writable")+":"+filepath.Join(base, "good")); err != nil || got != good {
		t.Errorf("a trusted Chrome after a refused one: %q, %v", got, err)
	}
}

func TestAChromeSearchGivesAClosedDetail(t *testing.T) {
	chromeAppPaths = nil
	t.Cleanup(func() {
		chromeAppPaths = []string{"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "/Applications/Chromium.app/Contents/MacOS/Chromium"}
	})
	base := resolved(t, t.TempDir())
	t.Chdir(resolved(t, t.TempDir()))

	writable := filepath.Join(base, "writable", "chromium")
	writeProgram(t, writable, "#!/bin/sh\n", 0o775)
	plain := filepath.Join(base, "plain", "chromium")
	writeProgram(t, plain, "#!/bin/sh\n", 0o644)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(cwd, "bin", "chromium")
	writeProgram(t, inside, "#!/bin/sh\n", 0o755)

	for name, tc := range map[string]struct {
		path string
		want string
	}{
		"nothing there":         {filepath.Join(base, "missing"), ChromeNotFound},
		"a program others edit": {filepath.Join(base, "writable"), ChromeWritable},
		"not executable":        {filepath.Join(base, "plain"), ChromeNotAProgram},
		"under the directory":   {filepath.Join(cwd, "bin"), ChromeInWorkingDir},
		"a relative folder":     {"bin", ChromeNotAbsolute},
	} {
		_, err := FindChrome("", tc.path)
		got := ChromeDetail(err)
		if got != tc.want || !ValidChromeDetail(got) {
			t.Errorf("%s: %q, %v", name, got, err)
		}
		if err != nil && strings.Contains(got, string(filepath.Separator)) {
			t.Errorf("%s: the detail holds a path: %q", name, got)
		}
	}

	if os.Getuid() != 0 {
		hidden := filepath.Join(base, "hidden")
		writeProgram(t, filepath.Join(hidden, "chromium"), "#!/bin/sh\n", 0o755)
		if err := os.Chmod(hidden, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(hidden, 0o755) })
		if got := ChromeDetail(func() error { _, err := FindChrome("", hidden); return err }()); got != ChromeUnreadable {
			t.Errorf("a folder this user can't read: %q", got)
		}
	}

	first := filepath.Join(base, "first-writable", "chromium")
	writeProgram(t, first, "#!/bin/sh\n", 0o775)
	second := filepath.Join(base, "second-plain", "chromium")
	writeProgram(t, second, "#!/bin/sh\n", 0o644)
	_, err = FindChrome("", filepath.Join(base, "first-writable")+":"+filepath.Join(base, "second-plain"))
	if got := ChromeDetail(err); got != ChromeWritable {
		t.Errorf("the first refusal is the one kept: %q", got)
	}
	_, err = FindChrome("", filepath.Join(base, "second-plain")+":"+filepath.Join(base, "first-writable"))
	if got := ChromeDetail(err); got != ChromeNotAProgram {
		t.Errorf("the first refusal is the one kept, the other way round: %q", got)
	}

	foreign := filepath.Join(base, "foreign", "chromium")
	writeProgram(t, foreign, "#!/bin/sh\n", 0o755)
	if os.Getuid() == 0 {
		if err := os.Chown(foreign, 4242, 4242); err != nil {
			t.Fatal(err)
		}
	}
	oldUID := processUID
	processUID = func() int { return os.Getuid() + 1 }
	_, err = FindChrome("", filepath.Join(base, "foreign"))
	processUID = oldUID
	if got := ChromeDetail(err); got != ChromeForeignOwner {
		t.Errorf("a program of another user: %q, %v", got, err)
	}

	if got := ChromeDetail(nil); got != "" {
		t.Errorf("no error: %q", got)
	}
	if ValidChromeDetail("/home/person: not found") || ValidChromeDetail("") {
		t.Error("a detail outside the closed list was accepted")
	}
}

func TestAChromeInTheAccountsApplicationsIsFoundWhenTheTerminalStartsInTheHomeDirectory(t *testing.T) {
	home := resolved(t, t.TempDir())
	t.Setenv("HOME", home)
	app := filepath.Join(home, "Applications", "Google Chrome.app", "Contents", "MacOS", "Google Chrome")
	if err := os.MkdirAll(filepath.Dir(app), 0o755); err != nil {
		t.Fatal(err)
	}
	writeProgram(t, app, "#!/bin/sh\n", 0o755)
	other := filepath.Join(home, "project", "chromium")
	if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
		t.Fatal(err)
	}
	writeProgram(t, other, "#!/bin/sh\n", 0o755)

	t.Chdir(home)
	if got, err := trustedChrome(app); err != nil || got != app {
		t.Fatalf("by its own path: %q, %v", got, err)
	}
	if got, err := FindChrome(app, ""); err != nil || got != app {
		t.Fatalf("given by path: %q, %v", got, err)
	}
	if got, err := FindChrome(other, ""); err == nil {
		t.Fatalf("a program elsewhere under the home directory was accepted: %q", got)
	}

	t.Chdir(filepath.Join(home, "project"))
	if got, err := FindChrome(other, ""); err == nil {
		t.Fatalf("a program in the working directory was accepted: %q", got)
	}
	t.Chdir(filepath.Join(home, "Applications"))
	if got, err := FindChrome(app, ""); err == nil {
		t.Fatalf("a program in a working directory under the applications was accepted: %q", got)
	}
}
