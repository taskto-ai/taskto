package cliworker

import "testing"

func TestWindowsHookLinesRefuseWhatAShellWouldSplit(t *testing.T) {
	for _, path := range []string{`C:\Users\a b\taskto.exe`, `C:\x"y\s.sock`, `C:\x;y\s.sock`, `C:\x&y\s.sock`, `C:\x%y%\s.sock`, `C:\x'y\s.sock`} {
		if hookSafe.MatchString(path) {
			t.Fatal("accepted", path)
		}
	}
	for _, path := range []string{`C:\Users\RUNNER~1\AppData\Local\taskto.exe`, `C:\a\ap\sABCDEF12.sock`} {
		if !hookSafe.MatchString(path) {
			t.Fatal("refused", path)
		}
	}
	if windowsHookLine([]string{`C:\a\t.exe`, ApproveArg, `C:\a\s.sock`, "codex"}) != `C:\a\t.exe cli-approve C:\a\s.sock codex` {
		t.Fatal("hook line")
	}
}
