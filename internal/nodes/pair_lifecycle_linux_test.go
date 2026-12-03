package nodes

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestPairLifecycleStopsPeer(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := runNodePair(ctx, 1, 2, 3, 4, "/home/person"); err == nil {
		t.Fatal("cancelled startup succeeded")
	}
	for _, gateFirst := range []bool{false, true} {
		t.Run(map[bool]string{false: "node exits", true: "gate exits"}[gateFirst], func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			var nodeCmd, gateCmd *exec.Cmd
			var passed *os.File
			start := func(ctx context.Context, _, _ uint32, gate func(*os.File, int) (gateIdentity, error)) (nodeChild, error) {
				ipc, err := newSupervisorIPC()
				if err != nil {
					return nil, err
				}
				defer ipc.close()
				nodeScript := "exec sleep 30"
				if !gateFirst {
					nodeScript = "exit 0"
				}
				nodeCmd = exec.CommandContext(ctx, "/bin/sh", "-c", nodeScript)
				if err := nodeCmd.Start(); err != nil {
					return nil, err
				}
				passed = ipc.supervisorSocket
				identity, err := gate(passed, nodeCmd.Process.Pid)
				if err != nil {
					_ = nodeCmd.Process.Kill()
					_ = nodeCmd.Wait()
					return nil, err
				}
				for _, f := range gateCmd.ExtraFiles[len(gateCmd.ExtraFiles)-2:] {
					if _, err := f.Stat(); !errors.Is(err, os.ErrClosed) {
						t.Fatalf("the supervisor kept its copy of a gate pipe end: %v", err)
					}
				}
				if want := (gateIdentity{PID: testPID(gateCmd.Process.Pid), UID: 3, GID: 4}); identity != want {
					t.Fatalf("announced gate identity %+v, want %+v", identity, want)
				}
				ipc.supervisorSocket = nil
				t.Cleanup(func() { _ = passed.Close() })
				return nodeCommand{nodeCmd}, nil
			}
			prepare := func(ctx context.Context, _, _, _, _ uint32, _ string, socket *os.File, pid int) (*exec.Cmd, error) {
				if pid != nodeCmd.Process.Pid {
					t.Fatalf("gate got node PID %d, want %d", pid, nodeCmd.Process.Pid)
				}
				script := "exec sleep 30"
				if gateFirst {
					script = "exit 0"
				}
				gateCmd = exec.CommandContext(ctx, "/bin/sh", "-c", script)
				gateCmd.ExtraFiles = []*os.File{socket}
				return gateCmd, nil
			}
			_ = runNodePairWith(ctx, 1, 2, 3, 4, "/home/person", start, prepare, &pairRelay{})
			if ctx.Err() != nil {
				t.Fatal("pair did not stop promptly")
			}
			if nodeCmd.ProcessState == nil || gateCmd.ProcessState == nil {
				t.Fatal("children not reaped")
			}
			if _, err := passed.Stat(); !errors.Is(err, os.ErrClosed) {
				t.Fatalf("socket still open: %v", err)
			}
		})
	}
}

func TestPairLifecycleKillsAGateWhoseIdentityWasNotDelivered(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var gateCmd *exec.Cmd
	failure := errors.New("identity not delivered")
	start := func(ctx context.Context, _, _ uint32, gate func(*os.File, int) (gateIdentity, error)) (nodeChild, error) {
		ipc, err := newSupervisorIPC()
		if err != nil {
			return nil, err
		}
		defer ipc.close()
		if _, err := gate(ipc.supervisorSocket, 1234); err != nil {
			return nil, err
		}
		ipc.supervisorSocket = nil
		return nil, failure
	}
	prepare := func(ctx context.Context, _, _, _, _ uint32, _ string, socket *os.File, _ int) (*exec.Cmd, error) {
		gateCmd = exec.CommandContext(ctx, "/bin/sh", "-c", "exec sleep 30")
		gateCmd.ExtraFiles = []*os.File{socket}
		return gateCmd, nil
	}
	if err := runNodePairWith(ctx, 1, 2, 3, 4, "/home/person", start, prepare, &pairRelay{}); !errors.Is(err, failure) {
		t.Fatalf("got %v", err)
	}
	if ctx.Err() != nil || gateCmd == nil || gateCmd.ProcessState == nil {
		t.Fatal("gate was left running")
	}
}
