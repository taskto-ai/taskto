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
			start := func(ctx context.Context, _, _ uint32, gate func(*os.File, int) error) (nodeChild, error) {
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
				if err := gate(passed, nodeCmd.Process.Pid); err != nil {
					_ = nodeCmd.Process.Kill()
					_ = nodeCmd.Wait()
					return nil, err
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
			_ = runNodePairWith(ctx, 1, 2, 3, 4, "/home/person", start, prepare)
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
