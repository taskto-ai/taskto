package nodes

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestNodeLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name, script                           string
		startFail, gateFail, wantGate, success bool
	}{
		{name: "start failure", startFail: true},
		{name: "refused", script: "printf refused >&4; exec 4>&-; exec sleep 10"},
		{name: "timeout", script: "exec sleep 10"},
		{name: "gate failure", script: "printf 'taskto-node-ready\\n' >&4; exec 4>&-; exec sleep 10", gateFail: true, wantGate: true},
		{name: "transfer", script: "printf 'taskto-node-ready\\n' >&4; exec 4>&-; printf socket >&3", wantGate: true, success: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var ipc *supervisorIPC
			var cmd *exec.Cmd
			var files []*os.File
			prepare := func(ctx context.Context, uid, gid uint32, descriptors *supervisorIPC) (*exec.Cmd, error) {
				ipc = descriptors
				files = []*os.File{ipc.supervisorSocket, ipc.nodeSocket, ipc.readinessReader, ipc.readinessWriter}
				var err error
				cmd, err = prepareNodeChild(ctx, uid, gid, descriptors)
				if err != nil {
					return nil, err
				}
				cmd.SysProcAttr = nil
				if tc.startFail {
					cmd.Path = "/missing/taskto-fixture"
				} else {
					cmd.Path, err = exec.LookPath("sh")
					if err != nil {
						return nil, err
					}
					cmd.Args = []string{cmd.Path, "-c", tc.script}
				}
				return cmd, nil
			}
			called := false
			var socket *os.File
			gateErr := errors.New("gate failure")
			process, err := startNodeLifecycleWith(t.Context(), 1, 1, 100*time.Millisecond, prepare, func(f *os.File, _ int) error {
				called = true
				if ipc.nodeSocket != nil || ipc.readinessWriter != nil {
					t.Error("parent still owns child descriptors")
				}
				if tc.gateFail {
					socket = f
					return gateErr
				}
				socket = f
				return nil
			})
			if (err == nil) != tc.success || called != tc.wantGate {
				t.Fatalf("process %v, error %v, gate %v", process, err, called)
			}
			if tc.gateFail && !errors.Is(err, gateErr) {
				t.Fatalf("lost gate error: %v", err)
			}
			for i, file := range files {
				if tc.success && i == 0 {
					continue
				}
				if _, statErr := file.Stat(); !errors.Is(statErr, os.ErrClosed) {
					t.Fatalf("descriptor %d remains open: %v", i, statErr)
				}
			}
			if tc.success {
				defer socket.Close()
				data, readErr := io.ReadAll(socket)
				if readErr != nil || string(data) != "socket" {
					t.Fatalf("socket: %q, %v", data, readErr)
				}
				if err := process.Wait(); err != nil {
					t.Fatal(err)
				}
				if cmd.ProcessState == nil {
					t.Fatal("child command was not waited on")
				}
			} else {
				if cmd.Process != nil && cmd.ProcessState == nil {
					t.Fatal("child command was not waited on")
				}
				if socket != nil {
					if _, writeErr := socket.Write([]byte("x")); writeErr == nil {
						t.Fatal("socket remains open")
					}
				}
			}
		})
	}
}

func TestNodeLifecycleRejectsMissingGate(t *testing.T) {
	if process, err := startNodeLifecycle(context.Background(), 1, 1, nil); err == nil || process != nil {
		t.Fatal("accepted missing gate")
	}
}
