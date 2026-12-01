package nodes

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGateFilesystemChild(t *testing.T) {
	if os.Getenv("TASKTO_GATE_TEST_CHILD") != "1" {
		return
	}
	home := os.Getenv("TASKTO_GATE_TEST_HOME")
	program, args := "/bin/cat", []string{"cat", filepath.Join(home, "marker")}
	if target := os.Getenv("TASKTO_GATE_TEST_TOUCH"); target != "" {
		program, args = "/bin/touch", []string{"touch", target}
	}
	err := ExecGateWithHiddenHome(home, program, args, nil)
	t.Fatalf("gate setup: %v", err)
}

func TestGateFilesystemVisibility(t *testing.T) {
	if os.Getenv("TASKTO_GATE_MOUNT_TEST") != "1" {
		t.Skip("requires a privileged Linux test container")
	}
	home := t.TempDir()
	marker := filepath.Join(home, "marker")
	if err := os.WriteFile(marker, []byte("visible"), 0600); err != nil {
		t.Fatal(err)
	}
	ordinary, err := exec.Command("/bin/cat", marker).Output()
	if err != nil || string(ordinary) != "visible" {
		t.Fatalf("ordinary child: %q %v", ordinary, err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(binary, "-test.run=^TestGateFilesystemChild$")
	cmd.Env = append(os.Environ(), "TASKTO_GATE_TEST_CHILD=1", "TASKTO_GATE_TEST_HOME="+home)
	output, err := cmd.CombinedOutput()
	if err == nil || strings.Contains(string(output), "visible") {
		t.Fatalf("confined child: %q %v", output, err)
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || strings.Contains(string(output), "gate setup:") {
		t.Fatalf("confinement setup or visibility failed: %s", output)
	}
	if got, err := os.ReadFile(marker); err != nil || string(got) != "visible" {
		t.Fatalf("parent marker: %q %v", got, err)
	}
}

func TestGateFilesystemRejectsInvalidPaths(t *testing.T) {
	for _, home := range []string{"", "/", "relative", "/tmp/../tmp"} {
		if err := ExecGateWithHiddenHome(home, "/bin/true", nil, nil); err == nil {
			t.Fatalf("accepted %q", home)
		}
	}
}

func TestGateFilesystemSetupFailureDoesNotExec(t *testing.T) {
	if os.Getenv("TASKTO_GATE_MOUNT_TEST") != "1" {
		t.Skip("requires a privileged Linux test container")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "executed")
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(binary, "-test.run=^TestGateFilesystemChild$")
	cmd.Env = append(os.Environ(), "TASKTO_GATE_TEST_CHILD=1", "TASKTO_GATE_TEST_HOME="+filepath.Join(dir, "missing"), "TASKTO_GATE_TEST_TOUCH="+target)
	output, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(output), "hide gate home:") {
		t.Fatalf("expected mount failure: %s %v", output, err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("target executed or stat failed: %v", err)
	}
}
