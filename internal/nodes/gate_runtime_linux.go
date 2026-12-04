package nodes

import (
	"errors"
	"fmt"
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
	dup, err := unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, 3)
	if err != nil {
		return fmt.Errorf("duplicate gate socket: %w", err)
	}
	peer, err := newPeerConn(os.NewFile(uintptr(dup), "gate link"), metadata.NodePID, metadata.NodeUID, metadata.NodeGID)
	if err != nil {
		return err
	}
	return gateServe(peer, metadata)
}

func gateEntryFrom(start time.Time, verify func() (*os.File, gateMetadata, error), exchange func(int, gateMetadata, time.Time) error) error {
	deadline := start.Add(gateExchangeTimeout)
	file, metadata, err := verify()
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	return exchange(int(file.Fd()), metadata, deadline)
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
	return authenticateNodeMessage(fd, metadata.NodePID, metadata.NodeUID, metadata.NodeGID, deadline)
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
