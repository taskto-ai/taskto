//go:build linux || darwin

package nodes

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"sync/atomic"
	"time"
)

var pairStopWait = 15 * time.Second

var errPairStopTimeout = errors.New("the other child of the pair did not exit in time after it was stopped")

func runNodePair(ctx context.Context, nodeUID, nodeGID, gateUID, gateGID uint32, home string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	listener, err := listenPairControl(pairControlDir, 0)
	if err != nil {
		return err
	}
	relay := &pairRelay{}
	stopHousekeeping, err := startHousekeeping(ctx)
	if err != nil {
		_ = listener.Close()
		return err
	}
	defer stopHousekeeping()
	return superviseWithControl(ctx, func(ctx context.Context) { servePairControl(ctx, listener, 0, relay.submit) }, func(ctx context.Context) error {
		return superviseLoop(ctx, realSuperviseClock(), reportSupervised, verifiedLifecycle(verifyInstalledAccounts, gateUID, gateGID, nodeUID, nodeGID, home, func(ctx context.Context) error {
			return nodePairLifecycle(ctx, nodeUID, nodeGID, gateUID, gateGID, home, relay)
		}))
	})
}

func superviseWithControl(ctx context.Context, serve func(context.Context), loop func(context.Context) error) error {
	loopCtx, stopLoop := context.WithCancel(ctx)
	defer stopLoop()
	lost := watchPairControl(loopCtx, serve, stopLoop)
	err := loop(loopCtx)
	if lost() {
		return errPairControlLost
	}
	return err
}

var errPairControlLost = errors.New("the pairing control socket stopped serving")

func watchPairControl(ctx context.Context, serve func(context.Context), stop context.CancelFunc) func() bool {
	var lost atomic.Bool
	go func() {
		serve(ctx)
		if ctx.Err() == nil {
			lost.Store(true)
			stop()
		}
	}()
	return lost.Load
}

func runNodePairWith(ctx context.Context, nodeUID, nodeGID, gateUID, gateGID uint32, home string,
	startNode func(context.Context, uint32, uint32, func(*os.File, int) (gateIdentity, error)) (nodeChild, error),
	prepareGate func(context.Context, uint32, uint32, uint32, uint32, string, *os.File, int) (*exec.Cmd, error),
	relay *pairRelay,
) error {
	if ctx == nil || startNode == nil || prepareGate == nil || relay == nil {
		return errors.New("invalid pair lifecycle configuration")
	}
	pipes, err := newPairPipes()
	if err != nil {
		return err
	}
	defer relay.detach(pipes)
	defer pipes.closeGateEnds()
	var gate *exec.Cmd
	node, err := startNode(ctx, nodeUID, nodeGID, func(socket *os.File, nodePID int) (gateIdentity, error) {
		cmd, err := prepareGate(ctx, gateUID, gateGID, nodeUID, nodeGID, home, socket, nodePID)
		if err != nil {
			return gateIdentity{}, err
		}
		cmd.ExtraFiles = append(cmd.ExtraFiles, pipes.gateRequest, pipes.gateReply)
		if err := cmd.Start(); err != nil {
			return gateIdentity{}, fmt.Errorf("start gate: %w", err)
		}
		pipes.closeGateEnds()
		gate = cmd
		if err := socket.Close(); err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			gate = nil
			return gateIdentity{}, fmt.Errorf("close gate socket: %w", err)
		}
		pid := cmd.Process.Pid
		if pid <= 0 || pid > math.MaxInt32 {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			gate = nil
			return gateIdentity{}, errors.New("invalid gate process ID")
		}
		return gateIdentity{PID: int32(pid), UID: gateUID, GID: gateGID}, nil
	})
	if err != nil {
		if gate != nil {
			_ = gate.Process.Kill()
			_ = gate.Wait()
		}
		return err
	}
	if node == nil || gate == nil {
		var failures []error
		if node != nil {
			if err := node.Kill(); err != nil {
				failures = append(failures, err)
			} else {
				_ = node.Wait()
			}
			if r, ok := node.(releasable); ok {
				failures = append(failures, r.Release())
			}
		}
		if gate != nil {
			_ = gate.Process.Kill()
			_ = gate.Wait()
		}
		return errors.Join(append(failures, errors.New("pair lifecycle did not start both children"))...)
	}
	relay.attach(pipes)
	return superviseChildren(ctx, node, gate)
}

type pairExit struct {
	gate bool
	err  error
}

type releasable interface{ Release() error }

func superviseChildren(ctx context.Context, node nodeChild, gate *exec.Cmd) error {
	done := make(chan pairExit, 2)
	go func() { done <- pairExit{err: node.Wait()} }()
	go func() { done <- pairExit{gate: true, err: gate.Wait()} }()
	var exits []pairExit
	var stopErrs []error
	select {
	case first := <-done:
		exits = append(exits, first)
	case <-ctx.Done():
	}
	stopNode := len(exits) == 0 || exits[0].gate
	stopGate := len(exits) == 0 || !exits[0].gate
	timer := time.NewTimer(pairStopWait)
	defer timer.Stop()
	stopped := make(chan error, 1)
	if stopNode {
		go func() { stopped <- node.Kill() }()
	}
	if stopGate {
		if err := gate.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			stopErrs = append(stopErrs, err)
		}
	}
	stopping, timedOut := stopNode, false
	for (len(exits) < 2 || stopping) && !timedOut {
		select {
		case exit := <-done:
			exits = append(exits, exit)
		case err := <-stopped:
			stopping = false
			if err != nil && !errors.Is(err, os.ErrProcessDone) {
				stopErrs = append(stopErrs, err)
			}
		case <-timer.C:
			timedOut = true
		}
	}
	if r, ok := node.(releasable); ok {
		stopErrs = append(stopErrs, r.Release())
		if stopping {
			if err := <-stopped; err != nil && !errors.Is(err, os.ErrProcessDone) && !errors.Is(err, context.Canceled) {
				stopErrs = append(stopErrs, err)
			}
		}
	}
	failures := []error{errors.New("node pair stopped")}
	for _, exit := range exits {
		failures = append(failures, exit.err)
	}
	if len(exits) < 2 {
		failures = append(failures, errPairStopTimeout)
	}
	return errors.Join(append(append(failures, stopErrs...), ctx.Err())...)
}
