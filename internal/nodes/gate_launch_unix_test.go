//go:build linux || darwin

package nodes

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"
)

func gateLaunchMetadata(t *testing.T) string {
	t.Helper()
	if os.Getuid() != 0 {
		t.Skip("requires root-owned fixture")
	}
	dir, err := os.MkdirTemp("/", "taskto-gate-launch-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "supervisor.json")
	if err := os.WriteFile(path, []byte(`{"gate_uid":123,"gate_gid":124,"node_uid":125,"node_gid":126,"node_home":"/home/person"}`), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPrepareGateChild(t *testing.T) {
	path := gateLaunchMetadata(t)
	ipc, err := newSupervisorIPC()
	if err != nil {
		t.Fatal(err)
	}
	defer ipc.close()
	cmd, err := prepareGateChildAt(t.Context(), 123, 124, 125, 126, "/home/person", ipc.supervisorSocket, 1234, path)
	if err != nil {
		t.Fatal(err)
	}
	selected := supervisorMetadata{123, 124, 125, 126, "/home/person"}
	env := []string{"PATH=/usr/bin:/bin", "LANG=C", gateMetadataFingerprintEnv + "=" + selected.fingerprint(), gateNodePIDEnv + "=1234"}
	if cmd.Path != nodeExecutable || !reflect.DeepEqual(cmd.Args, []string{nodeExecutable, "internal-gate-bootstrap"}) || !reflect.DeepEqual(cmd.Env, env) || gateSocketFD != 3 || !reflect.DeepEqual(cmd.ExtraFiles, []*os.File{ipc.supervisorSocket, ipc.supervisorSocket}) {
		t.Fatal("unexpected gate launch contract")
	}
	if cmd.SysProcAttr != nil {
		t.Fatal("bootstrap must retain privileges for setup")
	}
	fixture, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd.Path, cmd.Args, cmd.SysProcAttr = fixture, []string{fixture, "-c", "test /proc/self/fd/3 -ef /proc/self/fd/4 && printf gate >&3"}, nil
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 4)
	if _, err := io.ReadFull(ipc.nodeSocket, b); err != nil || string(b) != "gate" {
		t.Fatalf("socket: %q %v", b, err)
	}
}

func TestPrepareGateChildRejectsInvalidConfiguration(t *testing.T) {
	path := gateLaunchMetadata(t)
	ipc, err := newSupervisorIPC()
	if err != nil {
		t.Fatal(err)
	}
	defer ipc.close()
	for _, tc := range []struct {
		uid        uint32
		home, path string
		socket     *os.File
	}{
		{124, "/home/person", path, ipc.supervisorSocket},
		{123, "/home/other", path, ipc.supervisorSocket},
		{123, "/home/person", path + ".missing", ipc.supervisorSocket},
		{123, "/home/person", path, nil},
		{123, "/home/person", path, ipc.readinessReader},
	} {
		if cmd, err := prepareGateChildAt(t.Context(), tc.uid, 124, 125, 126, tc.home, tc.socket, 1234, tc.path); err == nil || cmd != nil {
			t.Fatal("accepted invalid configuration")
		}
	}
	if err := os.Chmod(path, 0620); err != nil {
		t.Fatal(err)
	}
	if cmd, err := prepareGateChildAt(t.Context(), 123, 124, 125, 126, "/home/person", ipc.supervisorSocket, 1234, path); err == nil || cmd != nil {
		t.Fatal("accepted untrusted metadata")
	}
}

func TestGateFixtureStartsOnlyAfterReadiness(t *testing.T) {
	path := gateLaunchMetadata(t)
	for _, ready := range []bool{false, true} {
		called := false
		var node *exec.Cmd
		prepare := func(ctx context.Context, uid, gid uint32, ipc *supervisorIPC) (*exec.Cmd, error) {
			cmd, err := prepareNodeChild(ctx, uid, gid, ipc)
			if err != nil {
				return nil, err
			}
			fixture, err := exec.LookPath("sh")
			if err != nil {
				return nil, err
			}
			script := "printf refused >&4; exec 4>&-; exec sleep 10"
			if ready {
				script = "printf 'taskto-node-ready\\n' >&4; exec 4>&-; exec sleep 10"
			}
			cmd.Path, cmd.Args, cmd.SysProcAttr = fixture, []string{fixture, "-c", script}, nil
			node = cmd
			return cmd, nil
		}
		child, err := startNodeLifecycleWith(t.Context(), 1, 2, time.Second, prepare, func(socket *os.File, pid int) (gateIdentity, error) {
			called = true
			cmd, err := prepareGateChildAt(t.Context(), 123, 124, 125, 126, "/home/person", socket, pid, path)
			if err != nil {
				return gateIdentity{}, err
			}
			fixture, err := exec.LookPath("sh")
			if err != nil {
				return gateIdentity{}, err
			}
			cmd.Path, cmd.Args, cmd.SysProcAttr = fixture, []string{fixture, "-c", "test -e /proc/self/fd/3 && test \"$TASKTO_GATE_NODE_PID\" = \"$1\"", "sh", strconv.Itoa(node.Process.Pid)}, nil
			if err := cmd.Run(); err != nil {
				return gateIdentity{}, err
			}
			return gateIdentity{PID: 99, UID: 123, GID: 124}, socket.Close()
		})
		if called != ready || (err == nil) != ready {
			t.Fatalf("ready %v: called %v, error %v", ready, called, err)
		}
		if child != nil {
			_ = child.Kill()
			_ = child.Wait()
		}
	}
}
