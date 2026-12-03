package nodes

import (
	"errors"
	"fmt"
	"math"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

func GateEntry() error {
	return gateEntryFrom(time.Now(), verifiedGateSocket, productionGateExchange)
}

func productionGateExchange(fd int, metadata gateMetadata, deadline time.Time) error {
	if err := runGateExchange(fd, metadata, deadline, checkNodeThreadsUntraced); err != nil {
		return err
	}
	return gatePairIntake(metadata)
}

func gateEntryFrom(start time.Time, verify func() (*os.File, gateMetadata, error), exchange func(int, gateMetadata, time.Time) error) error {
	deadline := start.Add(gateExchangeTimeout)
	file, metadata, err := verify()
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	if err := exchange(int(file.Fd()), metadata, deadline); err != nil {
		return err
	}
	return errors.New("gate runtime is not yet available")
}

func runGateExchange(fd int, metadata gateMetadata, deadline time.Time, untraced func(int32, time.Time) error) error {
	if err := untraced(metadata.NodePID, deadline); err != nil {
		return err
	}
	if err := authenticateNodeMessage(fd, metadata.NodePID, metadata.NodeUID, metadata.NodeGID, deadline); err != nil {
		return err
	}
	if err := sendAuthByte(fd, gateAuthByte, deadline); err != nil {
		return fmt.Errorf("send gate identity: %w", err)
	}
	if err := receiveFrame("node", fd, nodeCompatibility, metadata.NodePID, metadata.NodeUID, metadata.NodeGID, deadline); err != nil {
		return err
	}
	if err := sendBytes(fd, gateCompatibility, deadline); err != nil {
		return fmt.Errorf("send gate compatibility: %w", err)
	}
	return awaitNodeClose(fd, deadline)
}

func awaitNodeClose(fd int, deadline time.Time) error {
	if fd < 0 || fd > math.MaxInt32 {
		return errors.New("invalid gate socket descriptor")
	}
	halfClosed := false
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return errors.New("node did not finish the exchange")
		}
		ms := remaining.Milliseconds() + 1
		if ms > 1000 {
			ms = 1000
		}
		events := int16(unix.POLLIN)
		if halfClosed {
			events = 0
		}
		poll := []unix.PollFd{{Fd: int32(fd), Events: events}}
		n, err := unix.Poll(poll, int(ms))
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return fmt.Errorf("poll node: %w", err)
		}
		if n == 0 {
			continue
		}
		if !halfClosed && poll[0].Revents&(unix.POLLIN|unix.POLLERR) != 0 {
			var b [1]byte
			count, _, err := unix.Recvfrom(fd, b[:], unix.MSG_DONTWAIT)
			if err == unix.EINTR || err == unix.EAGAIN {
				continue
			}
			if err == unix.ECONNRESET {
				return nodeClosedBefore(deadline)
			}
			if err != nil {
				return fmt.Errorf("receive from node: %w", err)
			}
			if count > 0 {
				return errors.New("unexpected data from the node")
			}
			halfClosed = true
		}
		if poll[0].Revents&unix.POLLHUP != 0 {
			return nodeClosedBefore(deadline)
		}
	}
}

func nodeClosedBefore(deadline time.Time) error {
	if !time.Now().Before(deadline) {
		return errors.New("node did not finish the exchange")
	}
	return nil
}

func verifiedGateSocket() (*os.File, gateMetadata, error) {
	file := os.NewFile(uintptr(gateSocketFD), "gate socket")
	ok := false
	defer func() {
		if !ok {
			_ = file.Close()
		}
	}()
	metadata, err := readGateMetadata()
	if err != nil {
		return nil, gateMetadata{}, err
	}
	ruid, euid, suid := unix.Getresuid()
	rgid, egid, sgid := unix.Getresgid()
	groups, err := unix.Getgroups()
	if err != nil || !gateIDsMatch(ruid, euid, suid, rgid, egid, sgid, metadata.GateUID, metadata.GateGID) || len(groups) != 0 {
		return nil, gateMetadata{}, errors.New("gate identity verification failed")
	}
	nnp, err := unix.PrctlRetInt(unix.PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0)
	if err != nil || nnp != 1 {
		return nil, gateMetadata{}, errors.New("gate privilege verification failed")
	}
	var st unix.Stat_t
	if unix.Fstat(gateSocketFD, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFSOCK || st.Uid != 0 || st.Gid != 0 {
		return nil, gateMetadata{}, errors.New("invalid gate socket ownership")
	}
	domain, err := unix.GetsockoptInt(gateSocketFD, unix.SOL_SOCKET, unix.SO_DOMAIN)
	if err != nil || domain != unix.AF_UNIX {
		return nil, gateMetadata{}, errors.New("invalid gate socket domain")
	}
	kind, err := unix.GetsockoptInt(gateSocketFD, unix.SOL_SOCKET, unix.SO_TYPE)
	if err != nil || kind != unix.SOCK_STREAM {
		return nil, gateMetadata{}, errors.New("invalid gate socket type")
	}
	peer, err := unix.Getpeername(gateSocketFD)
	if err != nil {
		return nil, gateMetadata{}, errors.New("invalid gate socket peer")
	}
	if _, ok := peer.(*unix.SockaddrUnix); !ok {
		return nil, gateMetadata{}, errors.New("invalid gate socket peer")
	}
	ok = true
	return file, metadata, nil
}
