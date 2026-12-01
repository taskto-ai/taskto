package nodes

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"time"
)

const nodeReadinessTimeout = 10 * time.Second

func startNodeLifecycle(ctx context.Context, uid, gid uint32, startGate func(*os.File) error) (*os.Process, error) {
	return startNodeLifecycleWith(ctx, uid, gid, nodeReadinessTimeout, prepareNodeChild, startGate)
}

func startNodeLifecycleWith(ctx context.Context, uid, gid uint32, timeout time.Duration, prepare func(context.Context, uint32, uint32, *supervisorIPC) (*exec.Cmd, error), startGate func(*os.File) error) (*os.Process, error) {
	if timeout <= 0 || timeout > nodeReadinessTimeout || startGate == nil {
		return nil, fmt.Errorf("invalid lifecycle configuration")
	}
	ipc, err := newSupervisorIPC()
	if err != nil {
		return nil, err
	}
	defer ipc.close()
	cmd, err := prepare(ctx, uid, gid, ipc)
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, fmt.Errorf("start node: %w", err)
	}
	ipc.nodeSocket.Close()
	ipc.nodeSocket = nil
	ipc.readinessWriter.Close()
	ipc.readinessWriter = nil
	err = startGateWhenReady(cmd.Process, ipc.readinessReader, time.Now().Add(timeout), func() error {
		if err := startGate(ipc.supervisorSocket); err != nil {
			return err
		}
		ipc.supervisorSocket = nil
		return nil
	})
	ipc.readinessReader = nil
	if err != nil {
		return nil, err
	}
	return cmd.Process, nil
}
