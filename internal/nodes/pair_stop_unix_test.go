//go:build linux || darwin

package nodes

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"
)

type stuckNode struct {
	killErr error
	never   chan struct{}
}

func (n *stuckNode) Kill() error { return n.killErr }

func (n *stuckNode) Wait() error {
	<-n.never
	return nil
}

func TestAPairWhoseNodeCannotBeStoppedReturnsTheStopErrorAndNeverWaitsForeverForItsExit(t *testing.T) {
	previous := pairStopWait
	pairStopWait = 50 * time.Millisecond
	t.Cleanup(func() { pairStopWait = previous })
	killErr := errors.New("the node's job could not be booted out")
	node := &stuckNode{killErr: killErr, never: make(chan struct{})}
	t.Cleanup(func() { close(node.never) })
	startNode := func(_ context.Context, _, _ uint32, startGate func(*os.File, int) (gateIdentity, error)) (nodeChild, error) {
		read, write, err := os.Pipe()
		if err != nil {
			return nil, err
		}
		defer func() { _ = write.Close() }()
		if _, err = startGate(read, 4242); err != nil {
			return nil, err
		}
		return node, nil
	}
	prepare := func(context.Context, uint32, uint32, uint32, uint32, string, *os.File, int) (*exec.Cmd, error) {
		return exec.Command("/bin/sh", "-c", "exit 0"), nil
	}
	done := make(chan error, 1)
	go func() {
		done <- runNodePairWith(context.Background(), 501, 20, 300, 300, "/Users/p", startNode, prepare, &pairRelay{})
	}()
	select {
	case err := <-done:
		if !errors.Is(err, killErr) || !errors.Is(err, errPairStopTimeout) {
			t.Fatalf("got %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the pair waited for the exit of a node that was not stopped")
	}
}
