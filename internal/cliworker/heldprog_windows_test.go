package cliworker

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func copyExe(t *testing.T, dir, name string) string {
	t.Helper()
	src, err := os.Open(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	path := filepath.Join(dir, name)
	dst, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		t.Fatal(err)
	}
	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func ownDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func grantEveryone(t *testing.T, path string) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString("D:(A;;FA;;;WD)(A;;FA;;;BA)(A;;FA;;;SY)")
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
}

func TestAHeldProgramIsOpenedAndCannotBeReplacedWhileHeld(t *testing.T) {
	dir := ownDir(t)
	path := copyExe(t, dir, "claude.exe")
	held, err := openHeldProgram(path)
	if err != nil {
		t.Fatal(err)
	}
	defer held.close()
	if err := os.Remove(path); err == nil {
		t.Fatal("a held program was deleted")
	}
	if err := os.Rename(path, filepath.Join(dir, "other.exe")); err == nil {
		t.Fatal("a held program was renamed")
	}
	if f, err := os.OpenFile(path, os.O_WRONLY, 0); err == nil {
		f.Close()
		t.Fatal("a held program was opened for writing")
	}
}

func TestAProgramThatIsNotAnExecutableIsRefused(t *testing.T) {
	dir := ownDir(t)
	for _, name := range []string{"claude.cmd", "claude.bat", "claude.ps1", "claude"} {
		path := copyExe(t, dir, name)
		if held, err := openHeldProgram(path); !errors.Is(err, errUntrustedProgram) {
			if held != nil {
				held.close()
			}
			t.Errorf("%s = %v", name, err)
		}
	}
}

func TestAProgramEveryoneCanWriteIsRefused(t *testing.T) {
	dir := ownDir(t)
	path := copyExe(t, dir, "claude.exe")
	grantEveryone(t, path)
	if held, err := openHeldProgram(path); !errors.Is(err, errUntrustedProgram) {
		if held != nil {
			held.close()
		}
		t.Fatalf("err = %v", err)
	}
}

func TestAProgramInADirectoryEveryoneCanWriteIsRefused(t *testing.T) {
	dir := ownDir(t)
	path := copyExe(t, dir, "claude.exe")
	grantEveryone(t, dir)
	if held, err := openHeldProgram(path); !errors.Is(err, errUntrustedProgram) {
		if held != nil {
			held.close()
		}
		t.Fatalf("err = %v", err)
	}
}

func TestOnlyACleanAbsolutePathIsHeld(t *testing.T) {
	dir := ownDir(t)
	path := copyExe(t, dir, "claude.exe")
	for _, bad := range []string{"claude.exe", `.\claude.exe`, filepath.Join(dir, ".", "claude.exe"), filepath.Join(dir, "x", "..", "claude.exe"), filepath.Join(dir, "missing.exe")} {
		if held, err := openHeldProgram(bad); !errors.Is(err, errUntrustedProgram) {
			if held != nil {
				held.close()
			}
			t.Errorf("%q = %v", bad, err)
		}
	}
	held, err := openHeldProgram(path)
	if err != nil {
		t.Fatal(err)
	}
	held.close()
}
