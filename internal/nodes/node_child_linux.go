package nodes

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sync/atomic"

	"golang.org/x/sys/unix"
)

type nodeChildHandoff struct {
	claimed atomic.Bool
}

var inheritedNodeChild nodeChildHandoff

func AcceptNodeChild() (*os.File, error) {
	return inheritedNodeChild.accept(nodeSocketFD, nodeReadinessFD, ProtectNodeForHandoff)
}

func (h *nodeChildHandoff) accept(socketFD, readinessFD int, protect func() error) (*os.File, error) {
	if !h.claimed.CompareAndSwap(false, true) {
		return nil, errors.New("node child descriptors already claimed")
	}
	if socketFD < 3 || readinessFD < 3 || socketFD == readinessFD {
		return nil, errors.New("invalid node child descriptors")
	}
	socket := os.NewFile(uintptr(socketFD), "node socket")
	writer := os.NewFile(uintptr(readinessFD), "node readiness")
	success := false
	defer func() {
		if !success {
			socket.Close()
			writer.Close()
		}
	}()
	for _, fd := range []int{socketFD, readinessFD} {
		flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		if err != nil {
			return nil, fmt.Errorf("inspect node descriptor: %w", err)
		}
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, flags|unix.FD_CLOEXEC); err != nil {
			return nil, fmt.Errorf("protect node descriptor: %w", err)
		}
	}
	var stat unix.Stat_t
	if err := unix.Fstat(socketFD, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFSOCK {
		return nil, errors.New("invalid node socket")
	}
	kind, err := unix.GetsockoptInt(socketFD, unix.SOL_SOCKET, unix.SO_TYPE)
	if err != nil || kind != unix.SOCK_STREAM {
		return nil, errors.New("invalid node socket type")
	}
	if peer, err := unix.Getpeername(socketFD); err != nil {
		return nil, fmt.Errorf("inspect node socket peer: %w", err)
	} else if _, ok := peer.(*unix.SockaddrUnix); !ok {
		return nil, errors.New("invalid node socket peer")
	}
	if err := unix.Fstat(readinessFD, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFIFO {
		return nil, errors.New("invalid readiness pipe")
	}
	flags, err := unix.FcntlInt(uintptr(readinessFD), unix.F_GETFL, 0)
	if err != nil || flags&unix.O_ACCMODE != unix.O_WRONLY {
		return nil, errors.New("invalid readiness writer")
	}
	if err := signalNodeReady(writer, protect); err != nil {
		return nil, err
	}
	success = true
	return socket, nil
}

// NodeEntry sends the internal identity frame and waits for the gate to close.
// No general protocol is available until the gate can authenticate itself.
func NodeEntry() error {
	socket, err := AcceptNodeChild()
	if err != nil {
		return err
	}
	defer func() { _ = socket.Close() }()
	if n, err := socket.Write([]byte{1}); err != nil {
		return fmt.Errorf("send node identity: %w", err)
	} else if n != 1 {
		return io.ErrShortWrite
	}
	var b [1]byte
	if _, err := socket.Read(b[:]); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return errors.New("node runtime is not yet available")
}
