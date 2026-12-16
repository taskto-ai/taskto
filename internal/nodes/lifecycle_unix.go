//go:build linux || darwin

package nodes

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"time"
)

const (
	nodeReadinessTimeout = 10 * time.Second
	nodeHandshakeTimeout = 2 * nodeReadinessTimeout
	gateExchangeTimeout  = nodeHandshakeTimeout
)

type nodeCommand struct {
	*exec.Cmd
}

func (cmd nodeCommand) Kill() error { return cmd.Process.Kill() }

func startNodeLifecycle(ctx context.Context, uid, gid uint32, startGate func(*os.File, int) (gateIdentity, error)) (nodeChild, error) {
	return startNodeLifecycleWith(ctx, uid, gid, nodeReadinessTimeout, prepareNodeChild, startGate)
}

func startNodeLifecycleWith(ctx context.Context, uid, gid uint32, timeout time.Duration, prepare func(context.Context, uint32, uint32, *supervisorIPC) (*exec.Cmd, error), startGate func(*os.File, int) (gateIdentity, error)) (nodeChild, error) {
	if ctx == nil || timeout <= 0 || timeout > nodeReadinessTimeout || startGate == nil {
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
	ipc.identityReader.Close()
	ipc.identityReader = nil
	child := nodeCommand{Cmd: cmd}
	err = startGateWhenReady(child, ipc.readinessReader, time.Now().Add(timeout), func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		identity, err := startGate(ipc.supervisorSocket, cmd.Process.Pid)
		if err != nil {
			return err
		}
		ipc.supervisorSocket = nil
		writer := ipc.identityWriter
		ipc.identityWriter = nil
		return deliverGateIdentity(writer, identity)
	})
	ipc.readinessReader = nil
	if err != nil {
		return nil, err
	}
	return child, nil
}
