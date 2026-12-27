//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func onTerminal() bool {
	for fd := range 3 {
		if _, err := unix.IoctlGetWinsize(fd, unix.TIOCGWINSZ); err != nil {
			return false
		}
	}
	return true
}

func TestAProgramOthersCanChangeIsNotRun(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "claude")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		dir, file os.FileMode
		runs      bool
	}{{0o700, 0o700, true}, {0o755, 0o755, true}, {0o700, 0o600, false}, {0o700, 0o722, false}, {0o777, 0o755, false}} {
		if os.Chmod(dir, c.dir) != nil || os.Chmod(path, c.file) != nil {
			t.Fatal("chmod")
		}
		if _, state := findAgent("claude", []string{dir}); (state == "") != c.runs {
			t.Errorf("folder %o, file %o: %q", c.dir, c.file, state)
		}
	}
}
