package winsec

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestInstalledProgramIsOneOnlyWindowsOrAnAdministratorWrites(t *testing.T) {
	system, err := windows.GetSystemDirectory()
	must(t, err)
	cmd := filepath.Join(system, "cmd.exe")
	ran := 0
	run := func() error { ran++; return nil }
	if err := WithInstalledProgram(cmd, run); err != nil || ran != 1 {
		t.Fatalf("cmd.exe of Windows: %v, run %d times", err, ran)
	}
	dir := temp(t)
	own := filepath.Join(dir, "cmd.exe")
	src, err := os.Open(cmd)
	must(t, err)
	defer src.Close()
	dst, err := os.Create(own)
	must(t, err)
	_, err = io.Copy(dst, src)
	must(t, err)
	must(t, dst.Close())
	link := filepath.Join(dir, "System32")
	if out, err := exec.CommandContext(t.Context(), "cmd.exe", "/d", "/c", "mklink", "/J", link, system).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v: %s", err, out)
	}
	for name, path := range map[string]string{
		"a program the person can write": own,
		"a program behind a link":        filepath.Join(link, "cmd.exe"),
		"another kind of file":           filepath.Join(system, "kernel32.dll"),
		"a path that is not clean":       system + `\..\System32\cmd.exe`,
		"a missing program":              filepath.Join(system, "no-such-shell.exe"),
		"a folder":                       system,
	} {
		if err := WithInstalledProgram(path, run); err == nil || ran != 1 {
			t.Errorf("%s: %v, run %d times", name, err, ran)
		}
	}
}
