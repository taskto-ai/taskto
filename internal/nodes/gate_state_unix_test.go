//go:build linux || darwin

package nodes

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
)

func TestGateStateFixture(t *testing.T) {
	if path := os.Getenv("TASKTO_TEST_GATE_STATE"); path != "" {
		state, err := openGateStateAt(path, 12345, 12346)
		if os.Getenv("TASKTO_TEST_REJECT") != "" {
			if err == nil {
				_ = state.Close()
				t.Fatal("accepted untrusted state")
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		defer state.Close()
		credential, err := openGateCredential(state, 12345, 12346)
		if os.Getenv("TASKTO_TEST_BAD_CREDENTIAL") != "" {
			if err == nil {
				_ = credential.Close()
				t.Fatal("accepted untrusted credential")
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		_ = credential.Close()
		if _, err := openGateStateAt(path, 12344, 12346); err == nil {
			t.Fatal("accepted wrong identity")
		}
		return
	}
	if os.Geteuid() != 0 {
		t.Skip("requires isolated root fixture")
	}
	base, err := os.MkdirTemp("/", "taskto-gate-state-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	if err := os.Chmod(base, 0711); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(base, "state")
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(state, 12345, 12346); err != nil {
		t.Fatal(err)
	}
	cred := filepath.Join(state, "credential")
	if err := os.WriteFile(cred, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(cred, 12345, 12346); err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	childPath := filepath.Join(base, "nodes.test")
	if err := os.WriteFile(childPath, binary, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(childPath, 0755); err != nil {
		t.Fatal(err)
	}
	run := func(extra string) {
		t.Helper()
		cmd := exec.Command(childPath, "-test.run=^TestGateStateFixture$")
		cmd.Env = []string{"TASKTO_TEST_GATE_STATE=" + state, extra}
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 12345, Gid: 12346}}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("fixture: %v: %s", err, out)
		}
	}
	run("")
	alias := filepath.Join(state, "credential-link")
	if err := os.Link(cred, alias); err != nil {
		t.Fatal(err)
	}
	run("TASKTO_TEST_BAD_CREDENTIAL=1")
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}

	if err := os.Chown(cred, 12344, 12346); err != nil {
		t.Fatal(err)
	}
	run("TASKTO_TEST_BAD_CREDENTIAL=1")
	if err := os.Chown(cred, 12345, 12346); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cred, 0644); err != nil {
		t.Fatal(err)
	}
	run("TASKTO_TEST_BAD_CREDENTIAL=1")
	if err := os.Chmod(cred, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(cred); err != nil {
		t.Fatal(err)
	}
	run("TASKTO_TEST_BAD_CREDENTIAL=1")
	if err := os.Symlink("missing", cred); err != nil {
		t.Fatal(err)
	}
	run("TASKTO_TEST_BAD_CREDENTIAL=1")
	if err := os.Chmod(state, 0750); err != nil {
		t.Fatal(err)
	}
	run("TASKTO_TEST_REJECT=1")
	if err := os.Chmod(state, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(base, 0777); err != nil {
		t.Fatal(err)
	}
	run("TASKTO_TEST_REJECT=1")
}
