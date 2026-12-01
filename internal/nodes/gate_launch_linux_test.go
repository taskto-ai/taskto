package nodes

import (
	"context"
	"io"
	"os"
	"os/exec"
	"reflect"
	"testing"
	"time"
)

func TestPrepareGateChild(t *testing.T) {
	ipc, err := newSupervisorIPC()
	if err != nil {
		t.Fatal(err)
	}
	defer ipc.close()
	cmd, err := prepareGateChild(t.Context(), 123, 124, 125, 126, ipc.supervisorSocket)
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Path != nodeExecutable || !reflect.DeepEqual(cmd.Args, []string{nodeExecutable, "node", "gate"}) || !reflect.DeepEqual(cmd.Env, []string{"PATH=/usr/bin:/bin", "LANG=C"}) || gateSocketFD != 3 || !reflect.DeepEqual(cmd.ExtraFiles, []*os.File{ipc.supervisorSocket}) {
		t.Fatal("unexpected gate launch contract")
	}
	cred := cmd.SysProcAttr.Credential
	if cred == nil || cred.Uid != 123 || cred.Gid != 124 || cred.NoSetGroups || cred.Groups == nil || len(cred.Groups) != 0 {
		t.Fatalf("unexpected credentials: %+v", cred)
	}
	fixture, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd.Path, cmd.Args, cmd.SysProcAttr = fixture, []string{fixture, "-c", "printf gate >&3; test ! -e /proc/self/fd/4"}, nil
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 4)
	if _, err := io.ReadFull(ipc.nodeSocket, b); err != nil || string(b) != "gate" {
		t.Fatalf("socket: %q %v", b, err)
	}
}

func TestPrepareGateChildRejectsInvalidIdentity(t *testing.T) {
	ipc, err := newSupervisorIPC()
	if err != nil {
		t.Fatal(err)
	}
	defer ipc.close()
	for _, ids := range [][4]uint32{{0, 2, 3, 4}, {1, 0, 3, 4}, {1, 2, 0, 4}, {1, 2, 3, 0}, {^uint32(0), 2, 3, 4}, {1, ^uint32(0), 3, 4}, {1, 2, ^uint32(0), 4}, {1, 2, 3, ^uint32(0)}, {1, 2, 1, 4}, {1, 2, 3, 2}} {
		if cmd, err := prepareGateChild(t.Context(), ids[0], ids[1], ids[2], ids[3], ipc.supervisorSocket); err == nil || cmd != nil {
			t.Fatalf("accepted %v", ids)
		}
	}
	var noContext context.Context
	if cmd, err := prepareGateChild(noContext, 1, 2, 3, 4, ipc.supervisorSocket); err == nil || cmd != nil {
		t.Fatal("accepted nil context")
	}
	if cmd, err := prepareGateChild(t.Context(), 1, 2, 3, 4, nil); err == nil || cmd != nil {
		t.Fatal("accepted nil socket")
	}
}

func TestGateFixtureStartsOnlyAfterReadiness(t *testing.T) {
	for _, ready := range []bool{false, true} {
		called := false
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
			return cmd, nil
		}
		child, err := startNodeLifecycleWith(t.Context(), 1, 2, time.Second, prepare, func(socket *os.File) error {
			called = true
			cmd, err := prepareGateChild(t.Context(), 3, 4, 1, 2, socket)
			if err != nil {
				return err
			}
			fixture, err := exec.LookPath("sh")
			if err != nil {
				return err
			}
			cmd.Path, cmd.Args, cmd.SysProcAttr = fixture, []string{fixture, "-c", "test -e /proc/self/fd/3"}, nil
			if err := cmd.Run(); err != nil {
				return err
			}
			return socket.Close()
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
