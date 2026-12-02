package nodes

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

// The first exchange on the inherited stream identifies the protocol and its
// exact version. It does not authenticate the peer or authorize any operation.
var (
	nodeCompatibility = []byte("taskto-node\x00\x00\x00\x01")
	gateCompatibility = []byte("taskto-gate\x00\x00\x00\x01")
)

// exchangeCompatibility consumes the stream's first frames. The node sends
// first; the gate replies only after accepting the node's frame. On any error
// the stream is closed and cannot be used for subsequent traffic.
func exchangeCompatibility(conn net.Conn, node bool, deadline time.Time) (err error) {
	if conn == nil {
		return errors.New("missing compatibility connection")
	}
	defer func() {
		if err != nil {
			_ = conn.Close()
		}
	}()
	if deadline.IsZero() || !deadline.After(time.Now()) {
		return errors.New("invalid compatibility deadline")
	}
	if err = conn.SetDeadline(deadline); err != nil {
		return fmt.Errorf("set compatibility deadline: %w", err)
	}
	if node {
		err = writeCompatibility(conn, nodeCompatibility)
		if err == nil {
			err = readCompatibility(conn, gateCompatibility)
		}
	} else {
		err = readCompatibility(conn, nodeCompatibility)
		if err == nil {
			err = writeCompatibility(conn, gateCompatibility)
		}
	}
	if err != nil {
		return fmt.Errorf("compatibility exchange: %w", err)
	}
	if err = conn.SetDeadline(time.Time{}); err != nil {
		return fmt.Errorf("clear compatibility deadline: %w", err)
	}
	return nil
}

func writeCompatibility(w io.Writer, frame []byte) error {
	for len(frame) > 0 {
		n, err := w.Write(frame)
		if err != nil {
			return err
		}
		if n <= 0 || n > len(frame) {
			return io.ErrShortWrite
		}
		frame = frame[n:]
	}
	return nil
}

func readCompatibility(r io.Reader, expected []byte) error {
	frame := make([]byte, len(expected))
	if _, err := io.ReadFull(r, frame); err != nil {
		return err
	}
	if !bytes.Equal(frame, expected) {
		return errors.New("incompatible peer frame")
	}
	return nil
}
