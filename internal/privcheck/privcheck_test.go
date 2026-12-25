package privcheck_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	osuser "os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/privcheck"
)

func fakeEscalator(t *testing.T, name string, code int) string {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\nexit " + strconv.Itoa(code) + "\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func user(id int) func() int { return func() int { return id } }

func TestProblems(t *testing.T) {
	privcheck.SetStandardDirsForTest(t, nil)
	empty := t.TempDir()
	cases := []struct {
		name string
		p    privcheck.Process
		want []string
	}{
		{"a plain user", privcheck.Process{UID: user(1000), EUID: user(1000), Path: empty}, nil},
		{"root", privcheck.Process{UID: user(0), EUID: user(0), Path: empty}, []string{"runs as root"}},
		{"setuid root", privcheck.Process{UID: user(1000), EUID: user(0), Path: empty}, []string{"runs as root"}},
		{"root doesn't ask sudo", privcheck.Process{UID: user(0), EUID: user(0), Path: fakeEscalator(t, "sudo", 0)}, []string{"runs as root"}},
		{"passwordless sudo", privcheck.Process{UID: user(1000), EUID: user(1000), Path: fakeEscalator(t, "sudo", 0)}, []string{"`sudo -n true`", "sudo -k"}},
		{"sudo that asks for a password", privcheck.Process{UID: user(1000), EUID: user(1000), Path: fakeEscalator(t, "sudo", 1)}, nil},
		{"sudo with NOPASSWD for some commands", privcheck.Process{UID: user(1000), EUID: user(1000), Path: fakeSudoListing(t, "(root) NOPASSWD: /usr/bin/id")}, []string{"`sudo -n -l`", "NOPASSWD"}},
		{"sudo that is not asked for a password only to list", privcheck.Process{UID: user(1000), EUID: user(1000), Path: fakeSudoListing(t, "(root) /usr/bin/id")}, nil},
		{"sudo whose password rule only mentions the word", privcheck.Process{UID: user(1000), EUID: user(1000), Path: fakeSudoListing(t, "(root) PASSWD: /bin/echo NOPASSWD")}, nil},
		{"sudo with a passwordless command after a password one", privcheck.Process{UID: user(1000), EUID: user(1000), Path: fakeSudoListing(t, "(root) PASSWD: /bin/a, NOPASSWD: /bin/b")}, []string{"`sudo -n -l`"}},
		{"sudo whose defaults value ends in the flag after an escaped comma", privcheck.Process{UID: user(1000), EUID: user(1000), Path: fakeSudoListing(t, "Matching Defaults entries for me on host:\n    lecture_file=/notice\\,!authenticate, env_reset\n\nUser me may run the following commands on host:\n    (root) PASSWD: /bin/echo")}, nil},
		{"sudo whose password rule has an escaped comma before the word", privcheck.Process{UID: user(1000), EUID: user(1000), Path: fakeSudoListing(t, "(root) PASSWD: /bin/echo a\\, NOPASSWD:")}, nil},
		{"sudo with tags before NOPASSWD", privcheck.Process{UID: user(1000), EUID: user(1000), Path: fakeSudoListing(t, "(ALL : ALL) SETENV: NOPASSWD: ALL")}, []string{"`sudo -n -l`"}},
		{"sudo with no authentication at all", privcheck.Process{UID: user(1000), EUID: user(1000), Path: fakeSudoListing(t, "Matching Defaults entries for me on host:\n    env_reset, !authenticate")}, []string{"`sudo -n -l`"}},
		{"passwordless doas", privcheck.Process{UID: user(1000), EUID: user(1000), Path: fakeEscalator(t, "doas", 0)}, []string{"`doas -n true`"}},
		{"relative PATH entries are ignored", privcheck.Process{UID: user(1000), EUID: user(1000), Path: "."}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := c.p.Problems(context.Background())
			if c.want == nil {
				if len(got) != 0 {
					t.Fatalf("problems = %q, want none", got)
				}
				return
			}
			joined := strings.Join(got, "\n")
			for _, w := range c.want {
				if !strings.Contains(joined, w) {
					t.Errorf("problems = %q, want %q in them", got, w)
				}
			}
		})
	}
}

func TestSetuidFiles(t *testing.T) {
	root := t.TempDir()
	plain := filepath.Join(root, "bin", "plain")
	setuid := filepath.Join(root, "bin", "setuid")
	skipped := filepath.Join(root, "homes", "u1", "mine")
	for _, f := range []string{plain, setuid, skipped} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{setuid, skipped} {
		if err := os.Chmod(f, 0o4755); err != nil {
			t.Fatal(err)
		}
	}
	if info, err := os.Stat(setuid); err != nil || info.Mode()&os.ModeSetuid == 0 {
		t.Skip("this file system doesn't keep the setuid bit")
	}
	got, unreadable, more, err := privcheck.SetuidFiles(root, 0, filepath.Join(root, "homes"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != setuid || len(unreadable) != 0 || more {
		t.Errorf("setuid files = %q (unreadable %q, more %t), want only %s", got, unreadable, more, setuid)
	}
	if got, _, more, _ := privcheck.SetuidFiles(root, 1, filepath.Join(root, "homes")); len(got) != 1 || more {
		t.Errorf("limit 1 with one file: %q, more %t", got, more)
	}
	if err := os.Chmod(setuid, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, _, _, err := privcheck.SetuidFiles(root, 0, filepath.Join(root, "homes")); err != nil || len(got) != 0 {
		t.Errorf("after chmod: %q, %v", got, err)
	}

	if os.Geteuid() != 0 {
		locked := filepath.Join(root, "locked")
		if err := os.Mkdir(locked, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
		if _, unreadable, _, err := privcheck.SetuidFiles(root, 0); err != nil || len(unreadable) != 1 || unreadable[0] != locked {
			t.Errorf("unreadable = %q, %v", unreadable, err)
		}
	}
}

type fileWithoutInfo struct {
	fs.DirEntry
	err error
}

func (f fileWithoutInfo) Info() (fs.FileInfo, error) { return nil, f.err }

func TestAFileWhoseInfoFailsIsAnErrorUnlessItIsGone(t *testing.T) {
	gone := &fs.PathError{Op: "lstat", Path: "gone", Err: fs.ErrNotExist}
	if setuid, err := privcheck.HasSetuidBit(fileWithoutInfo{err: gone}); setuid || err != nil {
		t.Errorf("a file that is gone: %t, %v", setuid, err)
	}
	for _, want := range []error{fs.ErrPermission, errors.New("input/output error")} {
		failed := &fs.PathError{Op: "lstat", Path: "file", Err: want}
		if setuid, err := privcheck.HasSetuidBit(fileWithoutInfo{err: failed}); setuid || !errors.Is(err, want) {
			t.Errorf("a file whose info fails with %v: %t, %v", want, setuid, err)
		}
	}
}

func TestSetuidFilesListsAFileItCannotStat(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory that can be listed and not searched")
	}
	root := t.TempDir()
	dir := filepath.Join(root, "listed")
	file := filepath.Join(dir, "file")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	found, unreadable, more, err := privcheck.SetuidFiles(root, 0)
	if err != nil || len(found) != 0 || more || len(unreadable) != 1 || unreadable[0] != file {
		t.Errorf("found %q, unreadable %q, more %t, %v; want only %s unreadable", found, unreadable, more, err, file)
	}
}

func TestEnforce(t *testing.T) {
	if err := privcheck.Enforce("the agent sidecar", nil, false); err != nil {
		t.Errorf("no problems: %v", err)
	}
	err := privcheck.Enforce("the agent sidecar", []string{"it runs as root"}, false)
	if err == nil || !strings.Contains(err.Error(), "it runs as root") || !strings.Contains(err.Error(), "-"+privcheck.OverrideFlag) {
		t.Errorf("err = %v", err)
	}
	if err := privcheck.Enforce("the agent sidecar", []string{"it runs as root"}, true); err != nil {
		t.Errorf("with the override: %v", err)
	}
}

func TestProblemsLookOutsidePath(t *testing.T) {
	privcheck.SetStandardDirsForTest(t, []string{fakeEscalator(t, "sudo", 0)})
	got := privcheck.Process{UID: user(1000), EUID: user(1000), Path: t.TempDir()}.Problems(context.Background())
	if len(got) != 1 || !strings.Contains(got[0], "`sudo -n true`") {
		t.Errorf("problems = %q", got)
	}
}

func fakeSudoListing(t *testing.T, listing string) string {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\n[ \"$2\" = -l ] && { echo '" + listing + "'; exit 0; }\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "sudo"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestProblemsReadDoasRules(t *testing.T) {
	privcheck.SetStandardDirsForTest(t, nil)
	me, err := osuser.Current()
	if err != nil {
		t.Fatal(err)
	}
	conf := func(body string) {
		file := filepath.Join(t.TempDir(), "doas.conf")
		if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		privcheck.SetDoasConfsForTest(t, []string{file})
	}
	cases := []struct {
		name string
		conf string
		bin  bool
		want bool
	}{
		{"a rule for one command", "permit nopass " + me.Username + " as root cmd /usr/bin/id\n", true, true},
		{"a rule with options", "permit nopass setenv { A=B } keepenv " + me.Username + "\n", true, true},
		{"a rule for my group", "permit nopass :" + gid(t, me) + "\n", true, true},
		{"a rule that asks for a password", "permit persist " + me.Username + "\n", true, false},
		{"a rule for another target", "permit nopass " + me.Username + " as someone\n", true, false},
		{"a rule for another person", "permit nopass nobody-else-here\n", true, false},
		{"a rule that denies", "deny nopass " + me.Username + "\n", true, false},
		{"a trailing comment that mentions nopass", "permit persist " + me.Username + " # nopass\n", true, false},
		{"arguments that name this account", "permit nopass somebody-else cmd /bin/echo " + me.Username + "\n", true, false},
		{"arguments that say as", "permit nopass " + me.Username + " cmd /bin/echo as bob\n", true, true},
		{"a comment", "# permit nopass " + me.Username + "\n", true, false},
		{"no doas installed", "permit nopass " + me.Username + "\n", false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := t.TempDir()
			if c.bin {
				path = fakeEscalator(t, "doas", 1)
			}
			conf(c.conf)
			got := privcheck.Process{UID: user(1000), EUID: user(1000), Path: path}.Problems(context.Background())
			if (len(got) == 1 && strings.Contains(got[0], "without a password")) != c.want || len(got) > 1 {
				t.Fatalf("problems = %q, want a problem: %v", got, c.want)
			}
		})
	}
}

func gid(t *testing.T, u *osuser.User) string {
	t.Helper()
	g, err := osuser.LookupGroupId(u.Gid)
	if err != nil {
		t.Skip("no group name for the account")
	}
	return g.Name
}

func TestProblemsDoNotWaitForAChildThatHoldsAProbesOutput(t *testing.T) {
	privcheck.SetStandardDirsForTest(t, nil)
	dir := t.TempDir()
	script := "#!/bin/sh\nsleep 2 &\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "sudo"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	privcheck.Process{UID: user(1000), EUID: user(1000), Path: dir, Timeout: 100 * time.Millisecond}.Problems(context.Background())
	if took := time.Since(began); took > time.Second {
		t.Fatalf("the check took %v of a 100ms budget per probe", took)
	}
}

func fakeSudo(t *testing.T, script string, mode os.FileMode) string {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "sudo")
	if err := os.WriteFile(file, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, mode); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestOnlyAProbeThatRanAndSaidNoCountsAsNo(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs scripts, and an account that a file's mode stops")
	}
	privcheck.SetStandardDirsForTest(t, nil)
	for name, tc := range map[string]struct {
		path                string
		problem, unfinished bool
	}{
		"not installed":              {t.TempDir(), false, false},
		"it asks for a password":     {fakeSudo(t, "#!/bin/sh\nexit 1\n", 0o755), false, false},
		"not for this account":       {fakeSudo(t, "#!/bin/sh\nexit 0\n", 0o011), false, false},
		"it could not start":         {fakeSudo(t, "#!/nonexistent/interpreter\n", 0o755), false, true},
		"it was killed":              {fakeSudo(t, "#!/bin/sh\nkill -9 $$\n", 0o755), false, true},
		"it took too long":           {fakeSudo(t, "#!/bin/sh\nexec sleep 20\n", 0o755), false, true},
		"only the first one ended":   {fakeSudo(t, "#!/bin/sh\n[ \"$2\" = true ] && exit 1\nkill -9 $$\n", 0o755), false, true},
		"yes, its output still open": {fakeSudo(t, "#!/bin/sh\nsleep 1 &\nexit 0\n", 0o755), true, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := privcheck.Process{UID: user(1000), EUID: user(1000), Path: tc.path, Timeout: 500 * time.Millisecond}
			problems, unfinished := p.Check(context.Background())
			if (len(problems) > 0) != tc.problem || (unfinished != nil) != tc.unfinished {
				t.Fatalf("problems %q, unfinished %v", problems, unfinished)
			}
			if all := p.Problems(context.Background()); (len(all) > 0) != (tc.problem || tc.unfinished) {
				t.Fatalf("a caller that asks once was told %q", all)
			}
		})
	}
}
