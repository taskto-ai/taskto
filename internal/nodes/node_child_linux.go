package nodes

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

type nodeChildHandoff struct {
	claimed atomic.Bool
}

var inheritedNodeChild nodeChildHandoff

func (h *nodeChildHandoff) accept(socketFD, readinessFD, identityFD int, protect func() error, beforeReady func()) (*os.File, *os.File, error) {
	if !h.claimed.CompareAndSwap(false, true) {
		return nil, nil, errors.New("node child descriptors already claimed")
	}
	if socketFD < 3 || readinessFD < 3 || socketFD == readinessFD {
		return nil, nil, errors.New("invalid node child descriptors")
	}
	socket := os.NewFile(uintptr(socketFD), "node socket")
	writer := os.NewFile(uintptr(readinessFD), "node readiness")
	identity := os.NewFile(uintptr(identityFD), "gate identity")
	success := false
	defer func() {
		if !success {
			socket.Close()
			writer.Close()
			identity.Close()
		}
	}()
	for _, fd := range []int{socketFD, readinessFD, identityFD} {
		flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		if err != nil {
			return nil, nil, fmt.Errorf("inspect node descriptor: %w", err)
		}
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, flags|unix.FD_CLOEXEC); err != nil {
			return nil, nil, fmt.Errorf("protect node descriptor: %w", err)
		}
	}
	var stat unix.Stat_t
	if err := unix.Fstat(socketFD, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFSOCK {
		return nil, nil, errors.New("invalid node socket")
	}
	kind, err := unix.GetsockoptInt(socketFD, unix.SOL_SOCKET, unix.SO_TYPE)
	if err != nil || kind != unix.SOCK_STREAM {
		return nil, nil, errors.New("invalid node socket type")
	}
	if peer, err := unix.Getpeername(socketFD); err != nil {
		return nil, nil, fmt.Errorf("inspect node socket peer: %w", err)
	} else if _, ok := peer.(*unix.SockaddrUnix); !ok {
		return nil, nil, errors.New("invalid node socket peer")
	}
	if err := unix.Fstat(readinessFD, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFIFO {
		return nil, nil, errors.New("invalid readiness pipe")
	}
	flags, err := unix.FcntlInt(uintptr(readinessFD), unix.F_GETFL, 0)
	if err != nil || flags&unix.O_ACCMODE != unix.O_WRONLY {
		return nil, nil, errors.New("invalid readiness writer")
	}
	enabled, err := unix.GetsockoptInt(socketFD, unix.SOL_SOCKET, unix.SO_PASSCRED)
	if err != nil || enabled != 1 {
		return nil, nil, errors.New("node socket credentials not enabled")
	}
	if err := unix.Fstat(identityFD, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFIFO {
		return nil, nil, errors.New("invalid gate identity pipe")
	}
	flags, err = unix.FcntlInt(uintptr(identityFD), unix.F_GETFL, 0)
	if err != nil || flags&unix.O_PATH != 0 || flags&unix.O_ACCMODE != unix.O_RDONLY {
		return nil, nil, errors.New("invalid gate identity reader")
	}
	beforeReady()
	if err := signalNodeReady(writer, protect); err != nil {
		return nil, nil, err
	}
	success = true
	return socket, identity, nil
}

func NodeEntry() error { return NodeEntryWith(NodeOptions{}) }

type nodeAccept func(socketFD, readinessFD, identityFD int, protect func() error, beforeReady func()) (*os.File, *os.File, error)

type nodeRun func(ctx context.Context, opts NodeOptions, socket, identity *os.File, own func() (gateIdentity, error), deadline time.Time) error

func NodeEntryWith(opts NodeOptions) error {
	if err := refuseRoot(); err != nil {
		return err
	}
	return enterNode(inheritedNodeChild.accept, runNodeEntryWith, opts)
}

func enterNode(accept nodeAccept, run nodeRun, opts NodeOptions) error {
	var deadline time.Time
	socket, identity, err := accept(nodeSocketFD, nodeReadinessFD, nodeIdentityFD, protectAfterPrivilegeCheck, func() {
		deadline = time.Now().Add(nodeHandshakeTimeout)
	})
	if err != nil {
		return err
	}
	opts.watchSignals = true
	return run(context.Background(), opts, socket, identity, currentIdentity, deadline)
}

func runNodeEntry(socket, identity *os.File, own func() (gateIdentity, error), deadline time.Time) error {
	return runNodeEntryWith(context.Background(), NodeOptions{}, socket, identity, own, deadline)
}

func runNodeEntryWith(ctx context.Context, opts NodeOptions, socket, identity *os.File, own func() (gateIdentity, error), deadline time.Time) error {
	id, err := own()
	if err != nil {
		_ = socket.Close()
		_ = identity.Close()
		return err
	}
	return runNodeHandshakeWith(ctx, opts, socket, identity, id, deadline)
}

func runNodeHandshake(socket, identity *os.File, own gateIdentity, deadline time.Time) error {
	return runNodeHandshakeWith(context.Background(), NodeOptions{}, socket, identity, own, deadline)
}

func runNodeHandshakeWith(ctx context.Context, opts NodeOptions, socket, identity *os.File, own gateIdentity, deadline time.Time) error {
	defer func() { _ = socket.Close() }()
	defer func() { _ = identity.Close() }()
	gate, err := readGateIdentity(int(identity.Fd()), deadline)
	if err != nil {
		return err
	}
	if err := gate.differsFromNode(own.PID, own.UID, own.GID); err != nil {
		return err
	}
	fd := int(socket.Fd())
	if err := sendAuthByte(fd, nodeAuthByte, deadline); err != nil {
		return fmt.Errorf("send node identity: %w", err)
	}
	if err := authenticateGateMessage(fd, gate.PID, gate.UID, gate.GID, deadline); err != nil {
		return err
	}
	if err := sendBytes(fd, nodeCompatibility, deadline); err != nil {
		return fmt.Errorf("send node compatibility: %w", err)
	}
	if err := receiveFrame("gate", fd, gateCompatibility, gate.PID, gate.UID, gate.GID, deadline); err != nil {
		return err
	}
	if err := sendAuthByte(fd, nodeAuthByte, deadline); err != nil {
		return fmt.Errorf("send node acknowledgement: %w", err)
	}
	link, err := newPeerConn(socket, gate.PID, gate.UID, gate.GID)
	if err != nil {
		return err
	}
	if opts.Sweep != nil {
		if err := opts.Sweep(); err != nil {
			_ = link.Close()
			return fmt.Errorf("stop what an earlier run left: %w", err)
		}
	}
	account, err := readPinFrame(link, pinCompleteWithin)
	if err != nil {
		_ = link.Close()
		return fmt.Errorf("read the paired account: %w", err)
	}
	opts.Account = account
	return opts.serve(ctx, link)
}

func currentIdentity() (gateIdentity, error) {
	return identityOf(os.Getpid(), os.Getuid(), os.Getgid())
}

func identityOf(pid, uid, gid int) (gateIdentity, error) {
	if pid <= 0 || pid > math.MaxInt32 {
		return gateIdentity{}, errors.New("invalid node identity")
	}
	id := gateIdentity{PID: int32(pid), UID: uint32(int64(uid) & math.MaxUint32), GID: uint32(int64(gid) & math.MaxUint32)}
	if err := id.check(); err != nil {
		return gateIdentity{}, errors.New("invalid node identity")
	}
	return id, nil
}
