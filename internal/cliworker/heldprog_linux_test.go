//go:build linux

package cliworker

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func copyProgram(t *testing.T, dir, name, from string, mode os.FileMode) string {
	t.Helper()
	data, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func privateTemp(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "held")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func shellScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func runOutput(t *testing.T, name string, args ...string) string {
	t.Helper()
	out, err := exec.Command(name, args...).Output()
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return strings.TrimSpace(string(out))
}

func TestAProgramReplacedAfterItWasOpenedStillRunsTheFileThatWasChecked(t *testing.T) {
	dir := privateTemp(t)
	prog := copyProgram(t, dir, "cli", "/bin/sh", 0o755)
	held, err := openHeldProgram(prog)
	if err != nil {
		t.Fatal(err)
	}
	defer held.close()
	other := shellScript(t, dir, "other", "echo replaced")
	if err := os.Rename(other, prog); err != nil {
		t.Fatal(err)
	}
	target, err := held.target()
	if err != nil {
		t.Fatal(err)
	}
	if got := runOutput(t, target, "-c", "echo checked"); got != "checked" {
		t.Fatalf("the program that ran was %q, not the file that was checked", got)
	}
	if got := runOutput(t, prog, "-c", "echo checked"); got != "replaced" {
		t.Fatalf("the fixture did not replace the program: %q", got)
	}
}

func TestACheckedProgramInheritsNoDescriptorForItself(t *testing.T) {
	dir := privateTemp(t)
	prog := copyProgram(t, dir, "cli", "/bin/sh", 0o755)
	held, err := openHeldProgram(prog)
	if err != nil {
		t.Fatal(err)
	}
	defer held.close()
	target, err := held.target()
	if err != nil {
		t.Fatal(err)
	}
	fd := strings.TrimPrefix(target, "/proc/self/fd/")
	listing := runOutput(t, target, "-c", `for f in /proc/$$/fd/*; do echo "${f##*/}"; done`)
	for _, open := range strings.Fields(listing) {
		if open == fd {
			t.Fatalf("the program's own descriptor %s reached it (open: %q)", fd, listing)
		}
	}
}

func TestAnExecuteOnlyProgramIsRunFromItsDescriptor(t *testing.T) {
	dir := privateTemp(t)
	prog := copyProgram(t, dir, "cli", "/bin/sh", 0o111)
	held, err := openHeldProgram(prog)
	if err != nil {
		t.Fatal(err)
	}
	defer held.close()
	target, err := held.target()
	if err != nil {
		t.Fatal(err)
	}
	if target == prog {
		t.Fatal("a program is run by its path")
	}
	if got := runOutput(t, target, "-c", "echo ran"); got != "ran" {
		t.Fatalf("got %q", got)
	}
}

func TestAScriptKeepsItsOwnNameAndFolder(t *testing.T) {
	dir := privateTemp(t)
	shellScript(t, dir, "sibling", "echo from-the-sibling")
	prog := shellScript(t, dir, "cli", `exec "$(dirname "$0")/sibling"`)
	held, err := openHeldProgram(prog)
	if err != nil {
		t.Fatal(err)
	}
	defer held.close()
	target, err := held.target()
	if err != nil {
		t.Fatal(err)
	}
	if target != prog {
		t.Fatalf("a script is started at %q, not at its own path", target)
	}
	if got := runOutput(t, target); got != "from-the-sibling" {
		t.Fatalf("got %q", got)
	}
}

func TestAScriptReplacedBeforeItIsStartedIsRefused(t *testing.T) {
	dir := privateTemp(t)
	prog := shellScript(t, dir, "cli", "echo checked")
	held, err := openHeldProgram(prog)
	if err != nil {
		t.Fatal(err)
	}
	defer held.close()
	other := shellScript(t, dir, "other", "echo replaced")
	if err := os.Rename(other, prog); err != nil {
		t.Fatal(err)
	}
	if target, err := held.target(); !errors.Is(err, errUntrustedProgram) {
		t.Fatalf("a script that is not the checked file was started at %q: %v", target, err)
	}
}

func TestAProgramThatIsNotTrustedIsNeverOpened(t *testing.T) {
	dir := privateTemp(t)
	good := copyProgram(t, dir, "good", "/bin/sh", 0o755)
	groupWritable := copyProgram(t, dir, "group", "/bin/sh", 0o775)
	notExecutable := copyProgram(t, dir, "plain", "/bin/sh", 0o644)
	link := filepath.Join(dir, "link")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o700); err != nil {
		t.Fatal(err)
	}
	wide := filepath.Join(privateTemp(t), "wide")
	if err := os.Mkdir(wide, 0o700); err != nil {
		t.Fatal(err)
	}
	inWide := copyProgram(t, wide, "cli", "/bin/sh", 0o755)
	if err := os.Chmod(wide, 0o770); err != nil {
		t.Fatal(err)
	}
	trustedDirLink := filepath.Join(privateTemp(t), "dirlink")
	if err := os.Symlink(dir, trustedDirLink); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"a link":                      link,
		"a file others can write":     groupWritable,
		"a file with no execute bit":  notExecutable,
		"a pipe":                      fifo,
		"a folder others can write":   inWide,
		"a link to a trusted folder":  filepath.Join(trustedDirLink, "good"),
		"an unclean path":             dir + "/../" + filepath.Base(dir) + "/good",
		"a path that does not exist":  filepath.Join(dir, "missing"),
		"a folder that doesn't exist": filepath.Join(dir, "none", "cli"),
	} {
		if held, err := openHeldProgram(path); !errors.Is(err, errUntrustedProgram) {
			if held != nil {
				held.close()
			}
			t.Errorf("%s: %v", name, err)
		}
	}
	held, err := openHeldProgram(good)
	if err != nil {
		t.Fatalf("the control was refused: %v", err)
	}
	held.close()
	t.Chdir(dir)
	if held, err := openHeldProgram("good"); !errors.Is(err, errUntrustedProgram) {
		if held != nil {
			held.close()
		}
		t.Errorf("a relative path that names a trusted program was opened: %v", err)
	}
}

func TestOnlyRootAndTheEffectiveUserOwnATrustedProgramOrFolder(t *testing.T) {
	me := os.Geteuid() + 7
	was := trustedUID
	t.Cleanup(func() { trustedUID = was })
	trustedUID = func() int { return me }
	file := func(uid uint32, mode uint32) *unix.Stat_t {
		return &unix.Stat_t{Mode: unix.S_IFREG | mode, Uid: uid}
	}
	dir := func(uid uint32, mode uint32) *unix.Stat_t {
		return &unix.Stat_t{Mode: unix.S_IFDIR | mode, Uid: uid}
	}
	for name, tc := range map[string]struct {
		st   *unix.Stat_t
		dir  bool
		want bool
	}{
		"a file of the user":         {file(uint32(me), 0o755), false, true},
		"a file of root":             {file(0, 0o755), false, true},
		"a file of another user":     {file(uint32(me)+1, 0o755), false, false},
		"a folder of the user":       {dir(uint32(me), 0o755), true, true},
		"a folder of root":           {dir(0, 0o755), true, true},
		"a folder of another user":   {dir(uint32(me)+1, 0o755), true, false},
		"a file others can write":    {file(uint32(me), 0o757), false, false},
		"a file the group can write": {file(uint32(me), 0o775), false, false},
		"a file with no execute bit": {file(uint32(me), 0o644), false, false},
		"a folder as a file":         {dir(uint32(me), 0o755), false, false},
		"a file as a folder":         {file(uint32(me), 0o755), true, false},
	} {
		if got := trustedInfo(tc.st, tc.dir); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

func TestAFileTooShortToSayWhatItIsIsRefused(t *testing.T) {
	dir := privateTemp(t)
	prog := filepath.Join(dir, "cli")
	if err := os.WriteFile(prog, []byte("#"), 0o700); err != nil {
		t.Fatal(err)
	}
	held, err := openHeldProgram(prog)
	if err != nil {
		t.Fatal(err)
	}
	defer held.close()
	if target, err := held.target(); !errors.Is(err, errUntrustedProgram) {
		t.Fatalf("a one-byte file was started at %q: %v", target, err)
	}
}

const heldExecDir = "TASKTO_HELD_EXEC_DIR"

func TestHeldExecProcess(t *testing.T) {
	dir := os.Getenv(heldExecDir)
	if dir == "" {
		t.Skip("runs only as the child of the held exec tests")
	}
	prog := filepath.Join(dir, "cli")
	held, err := openHeldProgram(prog)
	if err != nil {
		os.Stderr.WriteString("open: " + err.Error() + "\n")
		os.Exit(3)
	}
	if err := os.Rename(filepath.Join(dir, "other"), prog); err != nil {
		os.Stderr.WriteString("swap: " + err.Error() + "\n")
		os.Exit(3)
	}
	err = held.exec([]string{prog, "-c", "echo checked"}, []string{"PATH=/usr/bin:/bin"})
	os.Stderr.WriteString("exec: " + err.Error() + "\n")
	os.Exit(4)
}

func runHeldExecChild(t *testing.T, dir string) (string, int) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestHeldExecProcess$")
	cmd.Env = append(os.Environ(), heldExecDir+"="+dir)
	out, err := cmd.CombinedOutput()
	code := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return string(out), code
}

func TestTheHelpersFinalExecStartsTheCheckedCompiledProgramWhateverTheNameNowIs(t *testing.T) {
	dir := privateTemp(t)
	copyProgram(t, dir, "cli", "/bin/sh", 0o755)
	shellScript(t, dir, "other", "echo replaced")
	out, code := runHeldExecChild(t, dir)
	if code != 0 || !strings.Contains(out, "checked") || strings.Contains(out, "replaced") {
		t.Fatalf("exit %d, output %q", code, out)
	}
}

func TestTheHelpersFinalExecRefusesAScriptThatIsNoLongerTheCheckedFile(t *testing.T) {
	dir := privateTemp(t)
	shellScript(t, dir, "cli", "echo checked")
	shellScript(t, dir, "other", "echo replaced")
	out, code := runHeldExecChild(t, dir)
	if code != 4 || strings.Contains(out, "replaced") || strings.Contains(out, "checked") {
		t.Fatalf("exit %d, output %q", code, out)
	}
}
