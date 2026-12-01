package nodes

import (
	"errors"
	"fmt"
	"os"
	"time"
)

type nodeChild interface {
	Kill() error
	Wait() (*os.ProcessState, error)
}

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
