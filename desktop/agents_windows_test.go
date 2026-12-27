package main

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func onTerminal() bool {
	for _, std := range []uint32{windows.STD_INPUT_HANDLE, windows.STD_OUTPUT_HANDLE, windows.STD_ERROR_HANDLE} {
		handle, err := windows.GetStdHandle(std)
		var mode uint32
		if err != nil || windows.GetConsoleMode(handle, &mode) != nil {
			return false
		}
	}
	return true
}

func TestAnAgentThatIsOnlyAScriptIsSaidToBeOne(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "codex.cmd"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if path, state := findAgent("codex", []string{dir}); state != agentScript || path != "" {
		t.Fatalf("%q %q", path, state)
	}
	installAgent(t, dir, "codex")
	if path, state := findAgent("codex", []string{dir}); state != "" || filepath.Ext(path) != ".exe" {
		t.Fatalf("%q %q", path, state)
	}
}
