package nodes

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
)

// runNodePair owns both children until they have exited. The gate receives its
// socket only after the node has reported protected readiness.
func runNodePair(ctx context.Context, nodeUID, nodeGID, gateUID, gateGID uint32) error {
	return runNodePairWith(ctx, nodeUID, nodeGID, gateUID, gateGID, startNodeLifecycle, prepareGateChild)
}

func runNodePairWith(ctx context.Context, nodeUID, nodeGID, gateUID, gateGID uint32,
	startNode func(context.Context, uint32, uint32, func(*os.File) error) (nodeChild, error),
	prepareGate func(context.Context, uint32, uint32, uint32, uint32, *os.File) (*exec.Cmd, error),
) error {
	if ctx == nil || startNode == nil || prepareGate == nil {
		return errors.New("invalid pair lifecycle configuration")
	}
	var gate *exec.Cmd
	node, err := startNode(ctx, nodeUID, nodeGID, func(socket *os.File) error {
		cmd, err := prepareGate(ctx, gateUID, gateGID, nodeUID, nodeGID, socket)
		if err != nil {
			return err
		}
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("start gate: %w", err)
		}
		gate = cmd
		// The parent must not keep a copy of the peer after Start.
		if err := socket.Close(); err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			gate = nil
			return fmt.Errorf("close gate socket: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if node == nil || gate == nil {
		if node != nil {
			_ = node.Kill()
			_ = node.Wait()
		}
		if gate != nil {
			_ = gate.Process.Kill()
			_ = gate.Wait()
		}
		return errors.New("pair lifecycle did not start both children")
	}
	type result struct {
		gate bool
		err  error
	}
	done := make(chan result, 2)
	go func() { done <- result{err: node.Wait()} }()
	go func() { done <- result{gate: true, err: gate.Wait()} }()
	first := <-done
	if first.gate {
		_ = node.Kill()
	} else {
		_ = gate.Process.Kill()
	}
	second := <-done
	return errors.Join(errors.New("node pair stopped"), first.err, second.err, ctx.Err())
}
