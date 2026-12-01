package main

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestGateBootstrapDispatch(t *testing.T) {
	if os.Getenv("TASKTO_TEST_GATE_DISPATCH") == "1" {
		os.Args = append([]string{"taskto", "internal-gate-bootstrap"}, os.Args[3:]...)
		main()
		return
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{nil, {"--help"}, {"--", "123"}} {
		commandArgs := append([]string{"-test.run=^TestGateBootstrapDispatch$", "--"}, args...)
		cmd := exec.Command(executable, commandArgs...)
		cmd.Env = append(os.Environ(), "TASKTO_TEST_GATE_DISPATCH=1")
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(string(out), "taskto internal-gate-bootstrap:") {
			t.Fatalf("args %q: output %q, err %v", args, out, err)
		}
	}
}
