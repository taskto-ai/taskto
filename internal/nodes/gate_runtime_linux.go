package nodes

import (
	"errors"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

func GateEntry() error {
	file, metadata, err := verifiedGateSocket()
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	if err := authenticateNodeMessage(gateSocketFD, metadata.NodePID, metadata.NodeUID, metadata.NodeGID, time.Now().Add(nodeReadinessTimeout)); err != nil {
		return err
	}
	if err := sendAuthByte(gateSocketFD, gateAuthByte); err != nil {
		return fmt.Errorf("send gate identity: %w", err)
	}
	return errors.New("gate runtime is not yet available")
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
	if err != nil || ruid != int(metadata.GateUID) || euid != int(metadata.GateUID) || suid != int(metadata.GateUID) || rgid != int(metadata.GateGID) || egid != int(metadata.GateGID) || sgid != int(metadata.GateGID) || len(groups) != 0 {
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
