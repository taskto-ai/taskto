package nodes

import (
	"os"
	"os/exec"
	"runtime"
	"testing"

	"golang.org/x/sys/unix"
)

func TestAProgramThatMayNotGainPrivilegesIsKnown(t *testing.T) {
	const child = "TASKTO_TEST_NO_NEW_PRIVS"
	if os.Getenv(child) != "" {
		runtime.LockOSThread()
		before := startedWithoutPrivileges()
		if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
			t.Fatal(err)
		}
		if inherited := exec.CommandContext(t.Context(), "/bin/sh", "-c", "grep -q '^NoNewPrivs:.1$' /proc/self/status").Run(); inherited != nil || !startedWithoutPrivileges() {
			t.Fatalf("before %v, inherited %v", before, inherited)
		}
		return
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), program, "-test.run=^TestAProgramThatMayNotGainPrivilegesIsKnown$")
	cmd.Env = append(os.Environ(), child+"=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
