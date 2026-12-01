package nodes

import (
	"errors"
	"fmt"
	"os"
	"time"
)

// nodeChild is the started node process owned by the supervisor until the gate starts.
type nodeChild interface {
	Kill() error
	Wait() (*os.ProcessState, error)
}

// startGateWhenReady consumes the readiness reader. On failure it stops and reaps
// the node; on success ownership of the running node remains with the caller.
func startGateWhenReady(child nodeChild, reader *os.File, deadline time.Time, startGate func() error) error {
	err := awaitNodeReady(reader, deadline)
	if err == nil {
		err = startGate()
	}
	if err == nil {
		return nil
	}
	killErr := child.Kill()
	_, waitErr := child.Wait()
	return errors.Join(fmt.Errorf("start gate: %w", err), killErr, waitErr)
}
