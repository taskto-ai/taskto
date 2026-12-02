package nodes

import (
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

// authenticateNodeMessage consumes one protocol byte bearing Linux credentials.
// SO_PASSCRED must have been enabled before the peer could send any data. The
// caller must close the socket on any error and must not use it concurrently.
func authenticateNodeMessage(fd int, pid int32, uid, gid uint32, deadline time.Time) error {
	if pid <= 0 || uid == 0 || gid == 0 || uid == ^uint32(0) || gid == ^uint32(0) {
		return errors.New("invalid expected node identity")
	}
	enabled, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_PASSCRED)
	if err != nil || enabled != 1 {
		return errors.New("node credentials not enabled")
	}
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return errors.New("node authentication timed out")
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
			return fmt.Errorf("poll node credentials: %w", err)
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
			return fmt.Errorf("receive node credentials: %w", err)
		}
		messages, parseErr := unix.ParseSocketControlMessage(oob[:oobn])
		// A hostile peer may send descriptors as ancillary data. Close every one
		// the kernel installed, even when the message is rejected.
		for _, message := range messages {
			if message.Header.Level == unix.SOL_SOCKET && message.Header.Type == unix.SCM_RIGHTS {
				fds, _ := unix.ParseUnixRights(&message)
				for _, received := range fds {
					_ = unix.Close(received)
				}
			}
		}
		if count != 1 || b[0] != 1 || flags&(unix.MSG_CTRUNC|unix.MSG_TRUNC) != 0 {
			return errors.New("invalid node authentication message")
		}
		if parseErr != nil || len(messages) != 1 {
			return errors.New("missing or invalid node credentials")
		}
		cred, err := unix.ParseUnixCredentials(&messages[0])
		if err != nil || cred.Pid != pid || cred.Uid != uid || cred.Gid != gid {
			return errors.New("node identity mismatch")
		}
		return nil
	}
}
