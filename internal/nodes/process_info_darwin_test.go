package nodes

import (
	"errors"
	"os/exec"
	"testing"
)

func TestAProcessThatExitedAndWasReapedIsNoProcess(t *testing.T) {
	cmd := exec.Command("/usr/bin/true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	if _, err := processInfo(pid); !errors.Is(err, errNoProcess) {
		t.Fatalf("processInfo: %v", err)
	}
	if _, err := processStartTime(int32(pid)); !errors.Is(err, errNoProcess) {
		t.Fatalf("processStartTime: %v", err)
	}
}
