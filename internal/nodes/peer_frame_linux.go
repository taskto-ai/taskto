package nodes

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"time"

	"golang.org/x/sys/unix"
)

const frameRightsRoom = 8

func receiveFrame(peerName string, fd int, expected []byte, pid int32, uid, gid uint32, deadline time.Time) error {
	return receiveFrameAt(peerName, fd, expected, pid, uid, gid, deadline, time.Now)
}

func receiveFrameAt(peerName string, fd int, expected []byte, pid int32, uid, gid uint32, deadline time.Time, now func() time.Time) error {
	if fd < 0 || fd > math.MaxInt32 {
		return fmt.Errorf("invalid %s socket descriptor", peerName)
	}
	if pid <= 0 || uid == 0 || gid == 0 || uid == ^uint32(0) || gid == ^uint32(0) {
		return fmt.Errorf("invalid expected %s identity", peerName)
	}
	enabled, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_PASSCRED)
	if err != nil || enabled != 1 {
		return fmt.Errorf("%s credentials not enabled", peerName)
	}
	frame := make([]byte, len(expected))
	oob := make([]byte, unix.CmsgSpace(unix.SizeofUcred)+unix.CmsgSpace(4*frameRightsRoom))
	for filled := 0; filled < len(frame); {
		remaining := deadline.Sub(now())
		if remaining <= 0 {
			return fmt.Errorf("%s compatibility timed out", peerName)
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
			return fmt.Errorf("poll %s compatibility: %w", peerName, err)
		}
		if n == 0 {
			continue
		}
		count, oobn, flags, _, err := unix.Recvmsg(fd, frame[filled:], oob, unix.MSG_DONTWAIT|unix.MSG_CMSG_CLOEXEC)
		if err == unix.EINTR || err == unix.EAGAIN {
			continue
		}
		if err == unix.ECONNRESET {
			return fmt.Errorf("%s closed before completing its frame: %w", peerName, io.ErrUnexpectedEOF)
		}
		if err != nil {
			return fmt.Errorf("receive %s compatibility: %w", peerName, err)
		}
		messages, parseErr := unix.ParseSocketControlMessage(oob[:oobn])
		closeReceivedRights(messages)
		if flags&(unix.MSG_CTRUNC|unix.MSG_TRUNC) != 0 {
			return fmt.Errorf("invalid %s compatibility message", peerName)
		}
		if count == 0 {
			return fmt.Errorf("%s closed before completing its frame: %w", peerName, io.ErrUnexpectedEOF)
		}
		if parseErr != nil || len(messages) != 1 {
			return fmt.Errorf("missing or invalid %s credentials", peerName)
		}
		cred, err := unix.ParseUnixCredentials(&messages[0])
		if err != nil || cred.Pid != pid || cred.Uid != uid || cred.Gid != gid {
			return fmt.Errorf("%s identity mismatch", peerName)
		}
		filled += count
	}
	if !bytes.Equal(frame, expected) {
		return errors.New("incompatible peer frame")
	}
	if !now().Before(deadline) {
		return fmt.Errorf("%s compatibility timed out", peerName)
	}
	return noPendingData(fd, peerName)
}

func noPendingData(fd int, peerName string) error {
	var b [1]byte
	n, _, err := unix.Recvfrom(fd, b[:], unix.MSG_PEEK|unix.MSG_DONTWAIT)
	if err == unix.EAGAIN || err == unix.ECONNRESET || (err == nil && n == 0) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect %s data: %w", peerName, err)
	}
	return fmt.Errorf("unexpected data from the %s after its frame", peerName)
}
