package winsec

import (
	"os"
	"os/exec"
	"testing"
)

func TestPlainDirectory(t *testing.T) {
	dir := temp(t)
	must(t, os.MkdirAll(dir+`\a\b`, 0700))
	must(t, CheckPlainDir(dir+`\a\b`))
	must(t, CheckPlainDir(dir))
	must(t, os.WriteFile(dir+`\file`, nil, 0600))
	want(t, CheckPlainDir(dir+`\file`), ErrObject)
	_, err := os.Stat(dir + `\missing`)
	if err == nil || CheckPlainDir(dir+`\missing`) == nil {
		t.Fatal("a missing directory was accepted")
	}
	for _, bad := range []string{dir + `\a:stream`, dir + `\NUL`, dir + `\a\..\a`, dir + `\a\b\`, `\\?\` + dir, `\\server\share\a`, `a\b`, `C:a`} {
		want(t, CheckPlainDir(bad), ErrName)
	}
}

func TestPlainDirectoryRefusesLinks(t *testing.T) {
	dir := temp(t)
	must(t, os.MkdirAll(dir+`\real\child`, 0700))
	must(t, os.Symlink(dir+`\real`, dir+`\symlink`))
	out, err := exec.CommandContext(t.Context(), "cmd.exe", "/d", "/c", "mklink", "/J", dir+`\junction`, dir+`\real`).CombinedOutput()
	if err != nil {
		t.Fatalf("mklink: %v: %s", err, out)
	}
	for _, link := range []string{`\symlink`, `\junction`} {
		want(t, CheckPlainDir(dir+link), ErrObject)
		want(t, CheckPlainDir(dir+link+`\child`), ErrObject)
	}
	must(t, CheckPlainDir(dir+`\real\child`))
}
