//go:build darwin

package cliworker

import (
	"debug/macho"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
)

func TestAProgramReplacedAfterItWasOpenedIsRefusedBeforeItIsStarted(t *testing.T) {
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
	if err := held.verify(); !errors.Is(err, errUntrustedProgram) {
		t.Fatalf("a file that is not the one checked passed: %v", err)
	}
	if err := held.exec([]string{prog}, nil); !errors.Is(err, errUntrustedProgram) {
		t.Fatalf("a file that is not the one checked was started: %v", err)
	}
}

func TestAProgramChangedInPlaceIsRefused(t *testing.T) {
	dir := privateTemp(t)
	prog := copyProgram(t, dir, "cli", "/bin/sh", 0o755)
	held, err := openHeldProgram(prog)
	if err != nil {
		t.Fatal(err)
	}
	defer held.close()
	if err := held.verify(); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(prog, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte{0}); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := held.verify(); !errors.Is(err, errUntrustedProgram) {
		t.Fatalf("a file changed after the check passed: %v", err)
	}
}

func TestAScriptChangedInPlaceIsRefused(t *testing.T) {
	dir := privateTemp(t)
	prog := shellScript(t, dir, "cli", "echo checked")
	held, err := openHeldProgram(prog)
	if err != nil {
		t.Fatal(err)
	}
	defer held.close()
	if err := os.WriteFile(prog, []byte("#!/bin/sh\necho changed\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := held.verify(); !errors.Is(err, errUntrustedProgram) {
		t.Fatalf("a script changed after the check passed: %v", err)
	}
}

func TestAProgramsFolderMovedAwayAfterTheCheckIsRefused(t *testing.T) {
	parent := privateTemp(t)
	dir := filepath.Join(parent, "bin")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	prog := shellScript(t, dir, "cli", "echo checked")
	held, err := openHeldProgram(prog)
	if err != nil {
		t.Fatal(err)
	}
	defer held.close()
	if err := os.Rename(dir, filepath.Join(parent, "moved")); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(parent, "bin")
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	shellScript(t, other, "cli", "echo replaced")
	if err := held.verify(); !errors.Is(err, errUntrustedProgram) {
		t.Fatalf("a folder that is not the one checked passed: %v", err)
	}
}

func TestACheckedProgramThatIsUntouchedIsStartedByItsPath(t *testing.T) {
	dir := privateTemp(t)
	prog := shellScript(t, dir, "cli", `echo "$0"`)
	held, err := openHeldProgram(prog)
	if err != nil {
		t.Fatal(err)
	}
	defer held.close()
	if err := held.verify(); err != nil {
		t.Fatal(err)
	}
	if got := runOutput(t, prog); got != prog {
		t.Fatalf("got %q", got)
	}
}

func TestACodeSignatureIsPartOfWhatIsChecked(t *testing.T) {
	dir := privateTemp(t)
	sh := copyProgram(t, dir, "sh", "/bin/sh", 0o755)
	other := copyProgram(t, dir, "ls", "/bin/ls", 0o755)
	script := shellScript(t, dir, "script", "echo")
	digest := func(path string) [32]byte {
		held, err := openHeldProgram(path)
		if err != nil {
			t.Fatal(err)
		}
		defer held.close()
		return held.signature
	}
	var none [32]byte
	if digest(sh) == none {
		t.Fatal("a signed program has no stable signature digest")
	}
	first, again := digest(sh), digest(sh)
	if first != again {
		t.Fatal("a signature digest is not stable")
	}
	if digest(sh) == digest(other) {
		t.Fatal("two programs have one signature digest")
	}
	if digest(script) == none {
		t.Fatal("a script has no stable content digest")
	}
	changed := shellScript(t, dir, "changed", "echo different")
	if digest(script) == digest(changed) {
		t.Fatal("two scripts have one digest")
	}
}

func TestTheHeldDescriptorsAreClosedOnExec(t *testing.T) {
	dir := privateTemp(t)
	prog := shellScript(t, dir, "cli", "echo")
	held, err := openHeldProgram(prog)
	if err != nil {
		t.Fatal(err)
	}
	defer held.close()
	for _, fd := range []int{held.file, held.dir} {
		flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFD, 0)
		if errno != 0 || flags&syscall.FD_CLOEXEC == 0 {
			t.Fatalf("descriptor %d is inherited by the program", fd)
		}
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
		"a link":                     link,
		"a file others can write":    groupWritable,
		"a file with no execute bit": notExecutable,
		"a pipe":                     fifo,
		"a folder others can write":  inWide,
		"a link to a trusted folder": filepath.Join(trustedDirLink, "good"),
		"an unclean path":            dir + "/../" + filepath.Base(dir) + "/good",
		"a path that does not exist": filepath.Join(dir, "missing"),
		"a relative path":            "good",
	} {
		if held, err := openHeldProgram(path); err == nil {
			held.close()
			t.Errorf("%s was opened", name)
		} else if !errors.Is(err, errUntrustedProgram) {
			t.Errorf("%s: %v", name, err)
		}
	}
	held, err := openHeldProgram(good)
	if err != nil {
		t.Fatal(err)
	}
	held.close()
}

func grantEveryoneWrite(t *testing.T, path string) {
	t.Helper()
	if out, err := exec.Command("/bin/chmod", "+a", "everyone allow write,delete,add_file,delete_child,writeattr", path).CombinedOutput(); err != nil {
		t.Skipf("this volume takes no ACLs: %v %s", err, out)
	}
}

func TestAProgramWithAnACLThatGrantsWriteIsNeverOpened(t *testing.T) {
	dir := privateTemp(t)
	prog := copyProgram(t, dir, "cli", "/bin/sh", 0o755)
	grantEveryoneWrite(t, prog)
	if held, err := openHeldProgram(prog); err == nil {
		held.close()
		t.Fatal("a program anyone may write through an ACL was opened")
	}
}

func TestAFolderWithAnACLThatGrantsWriteIsNeverOpened(t *testing.T) {
	dir := privateTemp(t)
	prog := copyProgram(t, dir, "cli", "/bin/sh", 0o755)
	grantEveryoneWrite(t, dir)
	if held, err := openHeldProgram(prog); err == nil {
		held.close()
		t.Fatal("a folder anyone may write through an ACL was opened")
	}
}

func TestAnAncestorWithAnACLThatGrantsWriteIsNeverOpened(t *testing.T) {
	outer := privateTemp(t)
	inner := filepath.Join(outer, "inner")
	if err := os.Mkdir(inner, 0o700); err != nil {
		t.Fatal(err)
	}
	prog := copyProgram(t, inner, "cli", "/bin/sh", 0o755)
	grantEveryoneWrite(t, outer)
	if held, err := openHeldProgram(prog); err == nil {
		held.close()
		t.Fatal("a program below a folder anyone may write through an ACL was opened")
	}
}

func TestAnACLThatGrantsWriteAfterTheCheckIsRefusedBeforeTheStart(t *testing.T) {
	dir := privateTemp(t)
	prog := copyProgram(t, dir, "cli", "/bin/sh", 0o755)
	held, err := openHeldProgram(prog)
	if err != nil {
		t.Fatal(err)
	}
	defer held.close()
	grantEveryoneWrite(t, dir)
	if err := held.verify(); !errors.Is(err, errUntrustedProgram) {
		t.Fatalf("an ACL added after the check passed: %v", err)
	}
}

func TestAnAncestorOthersCanWriteIsNeverOpened(t *testing.T) {
	outer := privateTemp(t)
	inner := filepath.Join(outer, "inner")
	if err := os.Mkdir(inner, 0o700); err != nil {
		t.Fatal(err)
	}
	prog := copyProgram(t, inner, "cli", "/bin/sh", 0o755)
	if err := os.Chmod(outer, 0o777); err != nil {
		t.Fatal(err)
	}
	if held, err := openHeldProgram(prog); err == nil {
		held.close()
		t.Fatal("a program below a folder others can write was opened")
	}
}

func TestAnAncestorThatBecomesWritableAfterTheCheckIsRefusedBeforeTheStart(t *testing.T) {
	outer := privateTemp(t)
	inner := filepath.Join(outer, "inner")
	if err := os.Mkdir(inner, 0o700); err != nil {
		t.Fatal(err)
	}
	prog := copyProgram(t, inner, "cli", "/bin/sh", 0o755)
	held, err := openHeldProgram(prog)
	if err != nil {
		t.Fatal(err)
	}
	defer held.close()
	if err := os.Chmod(outer, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := held.verify(); !errors.Is(err, errUntrustedProgram) {
		t.Fatalf("an ancestor opened to others after the check passed: %v", err)
	}
}

func TestAnAncestorOfAnotherOwnerIsNeverTrusted(t *testing.T) {
	dir := privateTemp(t)
	prog := copyProgram(t, dir, "cli", "/bin/sh", 0o755)
	was := trustedUID
	trustedUID = func() int { return os.Geteuid() + 1 }
	defer func() { trustedUID = was }()
	if held, err := openHeldProgram(prog); err == nil {
		held.close()
		t.Fatal("a program below folders of another account was opened")
	}
}

func TestAFolderLinkedThroughASymlinkedAncestorIsRefused(t *testing.T) {
	dir := privateTemp(t)
	prog := copyProgram(t, dir, "cli", "/bin/sh", 0o755)
	link := filepath.Join(privateTemp(t), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if held, err := openHeldProgram(filepath.Join(link, filepath.Base(prog))); err == nil {
		held.close()
		t.Fatal("a program reached through a link in its folder path was opened")
	}
}

func TestAnEditOfASignedProgramThatRestoresItsTimeIsKilledByTheKernelNotRun(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	image, err := macho.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	text := image.Section("__text")
	image.Close()
	if text == nil {
		t.Fatal("the test binary has no text section")
	}
	dir := privateTemp(t)
	prog := copyProgram(t, dir, "cli", exe, 0o755)
	if out, err := exec.Command(prog, "-test.run=^$").CombinedOutput(); err != nil {
		t.Fatalf("the signed copy does not run: %v %s", err, out)
	}
	held, err := openHeldProgram(prog)
	if err != nil {
		t.Fatal(err)
	}
	defer held.close()
	before, err := os.Stat(prog)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(prog, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	var b [1]byte
	at := int64(text.Offset) + 0x100
	if _, err := f.ReadAt(b[:], at); err != nil {
		t.Fatal(err)
	}
	b[0] ^= 0xff
	if _, err := f.WriteAt(b[:], at); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := os.Chtimes(prog, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := held.verify(); err != nil {
		t.Fatalf("the check is expected not to see an edit outside the signature that keeps size and time: %v", err)
	}
	cmd := exec.Command(prog, "-test.run=^$")
	runErr := cmd.Run()
	status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
	if runErr == nil || !ok || !status.Signaled() || status.Signal() != syscall.SIGKILL {
		t.Fatalf("an edited signed program was not killed by the kernel: %v", runErr)
	}
}
