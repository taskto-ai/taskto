package nodes

import (
	"errors"
	"fmt"
	"io"
	"math"
	"time"

	"golang.org/x/sys/unix"
)

const (
	nodeAuthByte = 1
	gateAuthByte = 2
)

func authenticateNodeMessage(fd int, pid int32, uid, gid uint32, deadline time.Time) error {
	return authenticatePeerMessage("node", nodeAuthByte, fd, pid, uid, gid, deadline)
}

func authenticateGateMessage(fd int, pid int32, uid, gid uint32, deadline time.Time) error {
	return authenticatePeerMessage("gate", gateAuthByte, fd, pid, uid, gid, deadline)
}

func authenticatePeerMessage(peerName string, want byte, fd int, pid int32, uid, gid uint32, deadline time.Time) error {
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
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return fmt.Errorf("%s authentication timed out", peerName)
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
			return fmt.Errorf("poll %s credentials: %w", peerName, err)
		}
		if n == 0 {
			continue
		}
		var b [1]byte
		oob := make([]byte, unix.CmsgSpace(unix.SizeofUcred))
		count, oobn, flags, _, err := unix.Recvmsg(fd, b[:], oob[:], unix.MSG_DONTWAIT|unix.MSG_CMSG_CLOEXEC)
		if err == unix.EINTR || err == unix.EAGAIN {
			continue
		}
		if err != nil {
			return fmt.Errorf("receive %s credentials: %w", peerName, err)
		}
		messages, parseErr := unix.ParseSocketControlMessage(oob[:oobn])
		closeReceivedRights(messages)
		if count != 1 || b[0] != want || flags&(unix.MSG_CTRUNC|unix.MSG_TRUNC) != 0 {
			return fmt.Errorf("invalid %s authentication message", peerName)
		}
		if parseErr != nil || len(messages) != 1 {
			return fmt.Errorf("missing or invalid %s credentials", peerName)
		}
		cred, err := unix.ParseUnixCredentials(&messages[0])
		if err != nil || cred.Pid != pid || cred.Uid != uid || cred.Gid != gid {
			return fmt.Errorf("%s identity mismatch", peerName)
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("%s authentication timed out", peerName)
		}
		return nil
	}
}

func closeReceivedRights(messages []unix.SocketControlMessage) {
	for _, message := range messages {
		if message.Header.Level == unix.SOL_SOCKET && message.Header.Type == unix.SCM_RIGHTS {
			fds, _ := unix.ParseUnixRights(&message)
			for _, received := range fds {
				_ = unix.Close(received)
			}
		}
	}
}

func sendAuthByte(fd int, value byte, deadline time.Time) error {
	return sendBytes(fd, []byte{value}, deadline)
}

func sendBytes(fd int, data []byte, deadline time.Time) error {
	for len(data) > 0 {
		if !time.Now().Before(deadline) {
			return errors.New("authentication send timed out")
		}
		n, err := unix.SendmsgN(fd, data, nil, nil, unix.MSG_NOSIGNAL|unix.MSG_DONTWAIT)
		if err == unix.EINTR {
			continue
		}
		if err == unix.EAGAIN {
			if err := waitWritable(fd, deadline); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if n <= 0 || n > len(data) {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

func waitWritable(fd int, deadline time.Time) error {
	if fd < 0 || fd > math.MaxInt32 {
		return errors.New("invalid socket descriptor")
	}
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return errors.New("authentication send timed out")
		}
		ms := remaining.Milliseconds() + 1
		if ms > 1000 {
			ms = 1000
		}
		poll := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLOUT}}
		n, err := unix.Poll(poll, int(ms))
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return fmt.Errorf("poll for sending: %w", err)
		}
		if n > 0 {
			return nil
		}
	}
}
