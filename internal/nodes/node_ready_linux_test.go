package nodes

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"golang.org/x/sys/unix"
)

func TestNodeProtectionRefusesUnverifiedState(t *testing.T) {
	for _, tc := range []struct {
		name     string
		dumpable int
		prctlErr error
		statuses []string
		ok       bool
	}{
		{"protected", 0, nil, []string{"TracerPid:\t0\n", "TracerPid:\t0\n"}, true},
		{"dumpable", 1, nil, []string{"TracerPid:\t0\n"}, false},
		{"prctl error", 0, errors.New("failed"), nil, false},
		{"traced worker", 0, nil, []string{"TracerPid:\t0\n", "TracerPid:\t42\n"}, false},
		{"missing", 0, nil, []string{"Name:\tnode\n"}, false},
		{"duplicate", 0, nil, []string{"TracerPid:\t0\nTracerPid:\t0\n"}, false},
		{"malformed", 0, nil, []string{"TracerPid:\t0 extra\n"}, false},
		{"empty task list", 0, nil, nil, false},
		{"unreadable worker", 0, nil, []string{"TracerPid:\t0\n", ""}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			taskDir := t.TempDir()
			for index, status := range tc.statuses {
				task := filepath.Join(taskDir, strconv.Itoa(100+index))
				if err := os.Mkdir(task, 0o700); err != nil {
					t.Fatal(err)
				}
				if status != "" {
					if err := os.WriteFile(filepath.Join(task, "status"), []byte(status), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			err := checkNodeProtection(func(int, uintptr, uintptr, uintptr, uintptr) (int, error) {
				return tc.dumpable, tc.prctlErr
			}, taskDir)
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
