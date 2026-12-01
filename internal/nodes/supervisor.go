package nodes

import (
	"errors"
	"fmt"
	"os"
	"time"
)

type nodeChild interface {
	Kill() error
	Wait() error
}

func startGateWhenReady(child nodeChild, reader *os.File, deadline time.Time, startGate func() error) (err error) {
	started := false
	defer func() {
		if !started {
			killErr := child.Kill()
			err = errors.Join(err, killErr, child.Wait())
		}
	}()
	err = awaitNodeReady(reader, deadline)
	if err == nil {
		err = startGate()
	}
	if err != nil {
		return fmt.Errorf("start gate: %w", err)
	}
	started = true
	return nil
}
