package nodes

import (
	"errors"
	"os"
	"os/exec"
	"testing"

	"golang.org/x/sys/unix"
)

func TestNodeProtectionRefusesUnverifiedState(t *testing.T) {
	for _, tc := range []struct {
		name     string
		dumpable int
		prctlErr error
		status   string
		readErr  error
		ok       bool
	}{
		{"protected", 0, nil, "Name:\tnode\nTracerPid:\t0\n", nil, true},
		{"dumpable", 1, nil, "TracerPid:\t0\n", nil, false},
		{"prctl error", 0, errors.New("failed"), "TracerPid:\t0\n", nil, false},
		{"traced", 0, nil, "TracerPid:\t42\n", nil, false},
		{"missing", 0, nil, "Name:\tnode\n", nil, false},
		{"duplicate", 0, nil, "TracerPid:\t0\nTracerPid:\t0\n", nil, false},
		{"malformed", 0, nil, "TracerPid:\t0 extra\n", nil, false},
		{"unreadable", 0, nil, "", os.ErrPermission, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkNodeProtection(func(int, uintptr, uintptr, uintptr, uintptr) (int, error) { return tc.dumpable, tc.prctlErr }, func(string) ([]byte, error) { return []byte(tc.status), tc.readErr })
			if (err == nil) != tc.ok || (err != nil && !errors.Is(err, ErrNodeNotProtected)) {
				t.Fatalf("unexpected result: %v", err)
			}
		})
	}
}

func TestProtectNodeInChild(t *testing.T) {
	if os.Getenv("TASKTO_NODE_PROTECTION_CHILD") == "1" {
		if err := ProtectNodeForHandoff(); err != nil {
			t.Fatal(err)
		}
		value, err := unix.PrctlRetInt(unix.PR_GET_DUMPABLE, 0, 0, 0, 0)
		if err != nil || value != 0 {
			t.Fatalf("dumpable: %d, %v", value, err)
		}
		return
	}
	if err := CheckHandoffPolicy(); err != nil {
		t.Skipf("kernel policy unavailable: %v", err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(binary, "-test.run=^TestProtectNodeInChild$")
	cmd.Env = append(os.Environ(), "TASKTO_NODE_PROTECTION_CHILD=1")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child: %v: %s", err, output)
	}
}
