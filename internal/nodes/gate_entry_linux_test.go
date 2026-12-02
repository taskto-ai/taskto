package nodes

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestGateEntryFixture(t *testing.T) {
	if os.Getenv("TASKTO_GATE_ENTRY_FIXTURE") != "1" {
		return
	}
	called := false
	err := gateBootstrapEntryAt(os.Getenv("TASKTO_GATE_ENTRY_METADATA"), os.Getenv(gateMetadataFingerprintEnv), os.Getenv(gateNodePIDEnv), func(metadata supervisorMetadata, pid int32) error {
		called = true
		if metadata != (supervisorMetadata{100, 101, 102, 103, "/home/person"}) || pid != 1234 {
			t.Fatal("wrong metadata")
		}
		return nil
	})
	want := os.Getenv("TASKTO_GATE_ENTRY_ACCEPT") == "1"
	if called != want || (err == nil) != want {
		t.Fatalf("called=%v err=%v want=%v", called, err, want)
	}
}

func TestGateEntryGuards(t *testing.T) {
	if os.Getuid() != 0 || os.Geteuid() != 0 {
		t.Skip("requires root-owned fixture")
	}
	dir, err := os.MkdirTemp("/", "taskto-gate-entry-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "supervisor.json")
	if err := os.WriteFile(path, []byte(validSupervisorMetadata), 0600); err != nil {
		t.Fatal(err)
	}
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	socket := os.NewFile(uintptr(fds[0]), "socket")
	peer := os.NewFile(uintptr(fds[1]), "peer")
	defer func() { _ = socket.Close(); _ = peer.Close() }()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	selected := supervisorMetadata{100, 101, 102, 103, "/home/person"}
	run := func(name, metadata, fingerprint, pid string, inherited *os.File, accept bool) {
		t.Helper()
		cmd := exec.Command(binary, "-test.run=^TestGateEntryFixture$")
		cmd.Env = append(os.Environ(), "TASKTO_GATE_ENTRY_FIXTURE=1", "TASKTO_GATE_ENTRY_METADATA="+metadata, gateMetadataFingerprintEnv+"="+fingerprint, gateNodePIDEnv+"="+pid)
		if accept {
			cmd.Env = append(cmd.Env, "TASKTO_GATE_ENTRY_ACCEPT=1")
		}
		if inherited != nil {
			cmd.ExtraFiles = []*os.File{inherited}
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s", name, err, out)
		}
	}
	run("valid", path, selected.fingerprint(), "1234", socket, true)
	for _, pid := range []string{"", "0", "-1", "2147483648", "invalid"} {
		run("invalid PID "+pid, path, selected.fingerprint(), pid, socket, false)
	}
	run("missing metadata", path+".missing", selected.fingerprint(), "1234", socket, false)
	run("missing socket", path, selected.fingerprint(), "1234", nil, false)
	run("missing fingerprint", path, "", "1234", socket, false)
	changed := strings.Replace(validSupervisorMetadata, "/home/person", "/home/other", 1)
	if err := os.WriteFile(path, []byte(changed), 0600); err != nil {
		t.Fatal(err)
	}
	run("changed metadata", path, selected.fingerprint(), "1234", socket, false)
	if err := os.WriteFile(path, []byte(validSupervisorMetadata), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0620); err != nil {
		t.Fatal(err)
	}
	run("untrusted metadata", path, selected.fingerprint(), "1234", socket, false)
}
