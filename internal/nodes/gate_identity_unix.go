//go:build linux || darwin

package nodes

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

func deliverGateIdentity(writer *os.File, id gateIdentity) error {
	if writer == nil {
		return errors.New("missing gate identity pipe")
	}
	frame, err := id.encode()
	if err != nil {
		_ = writer.Close()
		return err
	}
	_, writeErr := writer.Write(frame)
	closeErr := writer.Close()
	if writeErr != nil {
		return fmt.Errorf("deliver gate identity: %w", writeErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close gate identity pipe: %w", closeErr)
	}
	return nil
}

func readGateIdentity(fd int, deadline time.Time) (gateIdentity, error) {
	if fd < 0 || fd > math.MaxInt32 {
		return gateIdentity{}, errors.New("invalid gate identity descriptor")
	}
	frame := make([]byte, gateIdentitySize)
	filled := 0
	for {
		if err := waitReadable(fd, deadline); err != nil {
			return gateIdentity{}, err
		}
		var buffer [gateIdentitySize + 1]byte
		n, err := unix.Read(fd, buffer[:])
		if err == unix.EINTR || err == unix.EAGAIN {
			continue
		}
		if err != nil {
			return gateIdentity{}, fmt.Errorf("read gate identity: %w", err)
		}
		if n == 0 {
			break
		}
		if filled+n > gateIdentitySize {
			return gateIdentity{}, errors.New("invalid gate identity frame")
		}
		filled += copy(frame[filled:], buffer[:n])
	}
	if filled != gateIdentitySize {
		return gateIdentity{}, io.ErrUnexpectedEOF
	}
	if !time.Now().Before(deadline) {
		return gateIdentity{}, errors.New("gate identity timed out")
	}
	return decodeGateIdentity(frame)
}

func waitReadable(fd int, deadline time.Time) error {
	if fd < 0 || fd > math.MaxInt32 {
		return errors.New("invalid gate identity descriptor")
	}
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return errors.New("gate identity timed out")
		}
		ms := remaining.Milliseconds() + 1
		if ms > 1000 {
			ms = 1000
		}
		poll := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		n, err := unix.Poll(poll, int(ms))
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return fmt.Errorf("poll gate identity: %w", err)
		}
		if n > 0 {
			return nil
		}
	}
}
