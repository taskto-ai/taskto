package main

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestNodeInstallerCommandDispatch(t *testing.T) {
	if os.Getenv("TASKTO_TEST_INSTALLER_DISPATCH") == "1" {
		os.Args = append([]string{"taskto", "internal-node-installer"}, os.Args[3:]...)
		main()
		return
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{nil, {"--help"}, {"person", "other"}} {
		commandArgs := append([]string{"-test.run=^TestNodeInstallerCommandDispatch$", "--"}, args...)
		cmd := exec.Command(executable, commandArgs...)
		cmd.Env = append(os.Environ(), "TASKTO_TEST_INSTALLER_DISPATCH=1")
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(string(out), "taskto internal-node-installer:") {
			t.Fatalf("args %q: output %q, err %v", args, out, err)
		}
	}
}
