package nodes

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

var ErrNodeNotReady = errors.New("node is not ready")

const readinessMarker = "taskto-node-ready\n"

func newReadinessPipe() (reader, writer *os.File, err error) {
	return os.Pipe()
}

func awaitNodeReady(reader *os.File, deadline time.Time) error {
	defer reader.Close()
	if deadline.IsZero() {
		return fmt.Errorf("%w: missing deadline", ErrNodeNotReady)
	}
	if err := reader.SetReadDeadline(deadline); err != nil {
		return fmt.Errorf("%w: set deadline: %w", ErrNodeNotReady, err)
	}
	var message [len(readinessMarker) + 1]byte
	n, err := io.ReadFull(reader, message[:])
	if err != io.ErrUnexpectedEOF || !bytes.Equal(message[:n], []byte(readinessMarker)) {
		return fmt.Errorf("%w: invalid or missing marker", ErrNodeNotReady)
	}
	return nil
}

func signalNodeReady(writer *os.File, protect func() error) error {
	defer writer.Close()
	if err := protect(); err != nil {
		return err
	}
	if _, err := io.WriteString(writer, readinessMarker); err != nil {
		return fmt.Errorf("write node readiness: %w", err)
	}
	return nil
}
