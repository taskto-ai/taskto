package main

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestNodeInstallerCommandDispatch(t *testing.T) {
	if name := os.Getenv("TASKTO_TEST_INSTALLER_DISPATCH"); name != "" {
		os.Args = append([]string{"taskto", name}, os.Args[3:]...)
		main()
		return
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"internal-node-installer", "internal-node-setup"} {
		t.Run(name, func(t *testing.T) {
			for _, args := range [][]string{nil, {"--help"}, {"person", "other"}} {
				commandArgs := append([]string{"-test.run=^TestNodeInstallerCommandDispatch$", "--"}, args...)
				cmd := exec.Command(executable, commandArgs...)
				cmd.Env = append(os.Environ(), "TASKTO_TEST_INSTALLER_DISPATCH="+name)
				out, err := cmd.CombinedOutput()
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(string(out), "taskto "+name+":") {
					t.Fatalf("args %q: output %q, err %v", args, out, err)
				}
			}
		})
	}
}
