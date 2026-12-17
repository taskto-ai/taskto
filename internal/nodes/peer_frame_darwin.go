//go:build darwin

package nodes

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const frameRightsRoom = 512

var errPeerRights = errors.New("peer sent a descriptor")

var rightsReceivedHook func(fds []int)

func receivedRights(oob []byte) []int {
	var received []int
	messages, _ := unix.ParseSocketControlMessage(oob)
	for _, message := range messages {
		if message.Header.Level == unix.SOL_SOCKET && message.Header.Type == unix.SCM_RIGHTS {
			fds, _ := unix.ParseUnixRights(&message)
			received = append(received, fds...)
		}
	}
	return received
}

func receiveRefusingRights(conn *net.UnixConn, p []byte) (n int, rights bool, truncated bool, err error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, false, false, err
	}
	oob := make([]byte, unix.CmsgSpace(4*frameRightsRoom))
	var recvErr error
	readErr := raw.Read(func(fd uintptr) bool {
		syscall.ForkLock.RLock()
		defer syscall.ForkLock.RUnlock()
		var oobn, flags int
		for {
			n, oobn, flags, _, recvErr = unix.Recvmsg(int(fd), p, oob, 0)
			if recvErr != unix.EINTR {
				break
			}
		}
		if recvErr != nil {
			return recvErr != unix.EAGAIN
		}
		if oobn > 0 {
			rights = true
			fds := receivedRights(oob[:oobn])
			if rightsReceivedHook != nil {
				rightsReceivedHook(fds)
			}
			for _, received := range fds {
				unix.CloseOnExec(received)
				_ = unix.Close(received)
			}
		}
		truncated = flags&(unix.MSG_CTRUNC|unix.MSG_TRUNC) != 0
		return true
	})
	if readErr != nil {
		return 0, false, false, readErr
	}
	return n, rights, truncated, recvErr
}

func readNoRights(conn *net.UnixConn, p []byte) (int, error) {
	n, rights, truncated, err := receiveRefusingRights(conn, p)
	if rights || truncated {
		return 0, errPeerRights
	}
	if err != nil {
		return max(n, 0), err
	}
	if n <= 0 && len(p) > 0 {
		return 0, io.EOF
	}
	return n, nil
}

func receiveFrame(peerName string, conn *net.UnixConn, expected []byte, deadline time.Time) error {
	if err := conn.SetReadDeadline(deadline); err != nil {
		return fmt.Errorf("%s compatibility: %w", peerName, err)
	}
	frame := make([]byte, len(expected))
	for filled := 0; filled < len(frame); {
		n, err := readNoRights(conn, frame[filled:])
		filled += n
		if errors.Is(err, errPeerRights) {
			return fmt.Errorf("%s sent a descriptor: %w", peerName, err)
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return fmt.Errorf("%s compatibility timed out", peerName)
		}
		if errors.Is(err, io.EOF) || (err == nil && n == 0) {
			return fmt.Errorf("%s closed before completing its frame: %w", peerName, io.ErrUnexpectedEOF)
		}
		if err != nil {
			return fmt.Errorf("receive %s compatibility: %w", peerName, err)
		}
	}
	if !bytes.Equal(frame, expected) {
		return errors.New("incompatible peer frame")
	}
	if !time.Now().Before(deadline) {
		return fmt.Errorf("%s compatibility timed out", peerName)
	}
	return noPendingData(conn, peerName)
}

func noPendingData(conn *net.UnixConn, peerName string) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return fmt.Errorf("inspect %s data: %w", peerName, err)
	}
	var n int
	var peekErr error
	if err := raw.Control(func(fd uintptr) {
		var b [1]byte
		n, _, peekErr = unix.Recvfrom(int(fd), b[:], unix.MSG_PEEK|unix.MSG_DONTWAIT)
	}); err != nil {
		return fmt.Errorf("inspect %s data: %w", peerName, err)
	}
	if peekErr == unix.EAGAIN || peekErr == unix.ECONNRESET || (peekErr == nil && n == 0) {
		return nil
	}
	if peekErr != nil {
		return fmt.Errorf("inspect %s data: %w", peerName, peekErr)
	}
	return fmt.Errorf("unexpected data from the %s after its frame", peerName)
}

func sendFrame(conn *net.UnixConn, data []byte, deadline time.Time) error {
	if err := conn.SetWriteDeadline(deadline); err != nil {
		return err
	}
	_, err := conn.Write(data)
	return err
}
