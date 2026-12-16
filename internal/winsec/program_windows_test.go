package winsec

import (
	"os"
	"testing"
)

func TestProgramHeldThroughLaunch(t *testing.T) {
	p, dir := state(t)
	for _, name := range []string{"a.cmd", "a.BAT", "a.exe.cmd", "a.ps1", "a.com", "a.EXE"} {
		must(t, p.WriteNew(dir, name, []byte("program")))
		path := dir + `\` + name
		called := false
		err := WithProgram(path, p.Owner, func() error {
			called = true
			if os.Rename(path, path+".old") == nil || os.Rename(dir, dir+".old") == nil {
				t.Fatal("renamed during launch")
			}
			if os.WriteFile(path, nil, 0600) == nil {
				t.Fatal("overwrote during launch")
			}
			return nil
		})
		if name == "a.EXE" {
			must(t, err)
			if !called {
				t.Fatal("not launched")
			}
			must(t, os.Rename(path, path+".old"))
		} else if called || err == nil {
			t.Fatal(name)
		}
	}
}
