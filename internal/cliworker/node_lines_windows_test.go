package cliworker

import (
	"strings"
	"testing"
)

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

func TestWindowsLineTurnRecordsOneEnd(t *testing.T) {
	finished := Event{Status: StatusOK, Text: "answer"}
	stopped := Event{Status: StatusStopped, Text: "stopped"}
	for name, c := range map[string]struct {
		end      string
		cleaned  bool
		refuses  string
		done     Event
		recorded string
		status   Status
	}{
		"finished":                       {"turn-finished", true, "", finished, "turn-finished", StatusOK},
		"stopped":                        {"turn-stopped", true, "", stopped, "turn-stopped", StatusStopped},
		"finished, files left":           {"turn-finished", false, "", finished, "turn-failed", StatusFailed},
		"stopped, files left":            {"turn-stopped", false, "", stopped, "turn-failed", StatusFailed},
		"finished, not written":          {"turn-finished", true, "turn-finished", finished, "turn-failed", StatusFailed},
		"never started":                  {"", true, "", Event{Status: StatusFailed}, "", StatusFailed},
		"never started, with files left": {"", false, "", Event{Status: StatusFailed}, "", StatusFailed},
	} {
		var recorded []string
		done, missing := endLineTurn(func(event string) error {
			if event == c.refuses {
				return errStream
			}
			recorded = append(recorded, event)
			return nil
		}, c.end, c.cleaned, c.done, true)
		if strings.Join(recorded, " ") != c.recorded || done.Status != c.status {
			t.Errorf("%s: recorded %q, %+v", name, recorded, done)
		}
		if !c.cleaned && missing {
			t.Errorf("%s: a turn that left its files is tried again", name)
		}
	}
}
