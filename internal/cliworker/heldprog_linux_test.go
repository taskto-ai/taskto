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
		"a relative path":             "good",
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
}

func TestAProgramOfAnotherOwnerIsRefused(t *testing.T) {
	dir := privateTemp(t)
	prog := copyProgram(t, dir, "cli", "/bin/sh", 0o755)
	was := trustedUID
	t.Cleanup(func() { trustedUID = was })
	trustedUID = func() int { return os.Getuid() + 1 }
	if held, err := openHeldProgram(prog); !errors.Is(err, errUntrustedProgram) {
		if held != nil {
			held.close()
		}
		t.Fatalf("a program of another owner was opened: %v", err)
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
