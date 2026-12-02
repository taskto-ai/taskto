package nodes

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// GateEntry consumes the supervisor's metadata and checks the process after exec.
// The gate protocol is not enabled until its peer can also be authenticated.
func GateEntry() error {
	file, err := verifiedGateSocket()
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	return errors.New("gate runtime is not yet available")
}

func verifiedGateSocket() (*os.File, error) {
	// Take ownership immediately, including on every refusal.
	file := os.NewFile(uintptr(gateSocketFD), "gate socket")
	ok := false
	defer func() {
		if !ok {
			_ = file.Close()
		}
	}()
	metadata, err := readGateMetadata()
	if err != nil {
		return nil, err
	}
	ruid, euid, suid := unix.Getresuid()
	rgid, egid, sgid := unix.Getresgid()
	groups, err := unix.Getgroups()
	if err != nil || ruid != int(metadata.GateUID) || euid != int(metadata.GateUID) || suid != int(metadata.GateUID) || rgid != int(metadata.GateGID) || egid != int(metadata.GateGID) || sgid != int(metadata.GateGID) || len(groups) != 0 {
		return nil, errors.New("gate identity verification failed")
	}
	nnp, err := unix.PrctlRetInt(unix.PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0)
	if err != nil || nnp != 1 {
		return nil, errors.New("gate privilege verification failed")
	}
	var st unix.Stat_t
	if unix.Fstat(gateSocketFD, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFSOCK || st.Uid != 0 || st.Gid != 0 {
		return nil, errors.New("invalid gate socket ownership")
	}
	domain, err := unix.GetsockoptInt(gateSocketFD, unix.SOL_SOCKET, unix.SO_DOMAIN)
	if err != nil || domain != unix.AF_UNIX {
		return nil, errors.New("invalid gate socket domain")
	}
	kind, err := unix.GetsockoptInt(gateSocketFD, unix.SOL_SOCKET, unix.SO_TYPE)
	if err != nil || kind != unix.SOCK_STREAM {
		return nil, errors.New("invalid gate socket type")
	}
	peer, err := unix.Getpeername(gateSocketFD)
	if err != nil {
		return nil, errors.New("invalid gate socket peer")
	}
	if _, ok := peer.(*unix.SockaddrUnix); !ok {
		return nil, errors.New("invalid gate socket peer")
	}
	ok = true
	return file, nil
}
