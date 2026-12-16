//go:build darwin

package nodes

import (
	"errors"
	"fmt"
	"math"
	"net"

	"golang.org/x/sys/unix"
)

var errPeerRefused = errors.New("peer identity refused")

type peerExpectation struct {
	UID   uint32
	PID   int32
	Start string
}

type peerProbe struct {
	uid   func(fd int) (uint32, error)
	pid   func(fd int) (int32, error)
	start func(pid int32) (string, error)
}

var systemPeerProbe = peerProbe{uid: socketPeerUID, pid: socketPeerPID, start: processStartTime}

func socketPeerPID(fd int) (int32, error) {
	pid, err := unix.GetsockoptInt(fd, unix.SOL_LOCAL, unix.LOCAL_PEERPID)
	if err != nil {
		return 0, err
	}
	if pid <= 0 || pid > math.MaxInt32 {
		return 0, errors.New("no peer pid")
	}
	return int32(pid), nil
}

func processStartTime(pid int32) (string, error) {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", int(pid))
	if err != nil {
		return "", err
	}
	if pid <= 0 || kp.Proc.P_pid != pid {
		return "", fmt.Errorf("no process %d", pid)
	}
	t := kp.Proc.P_starttime
	return fmt.Sprintf("%d.%06d", t.Sec, t.Usec), nil
}

func (want peerExpectation) valid() bool {
	return want.UID != 0 && want.UID != ^uint32(0) && want.PID > 0 && want.Start != ""
}

func (p peerProbe) check(fd int, want peerExpectation) error {
	if !want.valid() {
		return fmt.Errorf("%w: invalid expectation", errPeerRefused)
	}
	uid, err := p.uid(fd)
	if err != nil || uid != want.UID {
		return fmt.Errorf("%w: uid", errPeerRefused)
	}
	first, err := p.pid(fd)
	if err != nil || first != want.PID {
		return fmt.Errorf("%w: pid", errPeerRefused)
	}
	start, err := p.start(first)
	if err != nil || start != want.Start {
		return fmt.Errorf("%w: start time", errPeerRefused)
	}
	second, err := p.pid(fd)
	if err != nil || second != first {
		return fmt.Errorf("%w: pid changed or peer gone", errPeerRefused)
	}
	return nil
}

func (p peerProbe) checkConn(conn *net.UnixConn, want peerExpectation) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return errors.Join(errPeerRefused, err)
	}
	var verdict error
	if err := raw.Control(func(fd uintptr) { verdict = p.check(int(fd), want) }); err != nil {
		return errors.Join(errPeerRefused, err)
	}
	return verdict
}

func verifyInheritedPair(fd int, creator uint32) error {
	var st unix.Stat_t
	if fd < 0 || unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFSOCK {
		return errors.New("invalid socket")
	}
	kind, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_TYPE)
	if err != nil || kind != unix.SOCK_STREAM || !socketIsUnixDomain(fd) {
		return errors.New("invalid socket type")
	}
	uid, err := socketPeerUID(fd)
	if err != nil || uid != creator {
		return errors.New("socket was not made by the expected account")
	}
	return nil
}
