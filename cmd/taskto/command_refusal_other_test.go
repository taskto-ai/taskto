//go:build !linux && !darwin

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"
)

func checkCommandRefusal(t *testing.T, args []string, want string) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, append([]string{"-test.run=^TestNodeCommandsUnsupported$", "--"}, args...)...)
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), "TASKTO_TEST_NODE_DISPATCH=1")
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || string(out) != want {
		t.Errorf("%q: output %q, err %v, want %q and exit 1", args, out, err, want)
	}
	if entries, err := os.ReadDir(cmd.Dir); err != nil || len(entries) != 0 {
		t.Errorf("%q: unexpected files %v, err %v", args, entries, err)
	}
}
