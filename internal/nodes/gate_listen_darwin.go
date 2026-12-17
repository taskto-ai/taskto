//go:build darwin

package nodes

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"

	"taskto.ai/taskto/internal/cliworker"
)

const (
	gateLinkLock   = "gate.lock"
	gateLinkDir    = "/private/var/run/taskto-gate"
	gateLinkSocket = "gate.sock"
)

var errGateLink = errors.New("untrusted gate link directory")

func prepareGateLinkDir(dir string, uid, gid uint32) error {
	return prepareGateLinkDirChecked(dir, uid, gid, func() error {
		return checkRootAncestors(dir, linkGate{UID: uid, Groups: []uint32{gid}})
	})
}

func prepareGateLinkDirChecked(dir string, uid, gid uint32, ancestors func() error) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return errGateLink
	}
	if err := ancestors(); err != nil {
		return errors.Join(errGateLink, err)
	}
	parent, err := openDirectoryNoLinks(filepath.Dir(dir))
	if err != nil {
		return errors.Join(errGateLink, err)
	}
	defer func() { _ = unix.Close(parent) }()
	name := filepath.Base(dir)
	if err := unix.Mkdirat(parent, name, 0700); err != nil && !errors.Is(err, unix.EEXIST) {
		return err
	}
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return errGateLink
	}
	defer func() { _ = unix.Close(fd) }()
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || (st.Uid != uid && !stateOwner(st.Uid)) {
		return errGateLink
	}
	if err := unix.Fchown(fd, int(uid), int(gid)); err != nil {
		return err
	}
	if err := unix.Fchmod(fd, 0755); err != nil {
		return err
	}
	if writable, err := cliworker.DescriptorWritableByACL(fd); err != nil || writable {
		return errGateLink
	}
	if unix.Fstat(fd, &st) != nil || st.Uid != uid || st.Mode&07777 != 0755 {
		return errGateLink
	}
	return nil
}

func checkGateLinkDir(dir string, owner uint32) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return errGateLink
	}
	var st unix.Stat_t
	if err := unix.Lstat(dir, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != owner || st.Mode&07777 != 0755 {
		return errGateLink
	}
	return nil
}

type gateListener struct {
	*net.UnixListener
	lock *os.File
}

func (l *gateListener) Close() error {
	return errors.Join(l.UnixListener.Close(), l.lock.Close())
}

func listenGateLink(dir string, owner uint32) (*gateListener, error) {
	if err := checkGateLinkDir(dir, owner); err != nil {
		return nil, err
	}
	dirFD, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errGateLink
	}
	defer func() { _ = unix.Close(dirFD) }()
	var held unix.Stat_t
	if unix.Fstat(dirFD, &held) != nil || held.Uid != owner || held.Mode&07777 != 0755 {
		return nil, errGateLink
	}
	lockFD, err := unix.Openat(dirFD, gateLinkLock, unix.O_RDWR|unix.O_CREAT|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	if unix.Fstat(lockFD, &held) != nil || held.Uid != owner || held.Mode&unix.S_IFMT != unix.S_IFREG || unix.Flock(lockFD, unix.LOCK_EX|unix.LOCK_NB) != nil {
		_ = unix.Close(lockFD)
		return nil, errGateLink
	}
	lock := os.NewFile(uintptr(lockFD), "gate link lock")
	listener, err := listenLockedGateLink(dir, owner)
	if err != nil {
		_ = lock.Close()
		return nil, err
	}
	return &gateListener{UnixListener: listener, lock: lock}, nil
}

func listenLockedGateLink(dir string, owner uint32) (*net.UnixListener, error) {
	path := filepath.Join(dir, gateLinkSocket)
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err == nil {
		if st.Mode&unix.S_IFMT != unix.S_IFSOCK || st.Uid != owner {
			return nil, errGateLink
		}
		if err := unix.Unlink(path); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, unix.ENOENT) {
		return nil, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := unix.Chmod(path, 0666); err != nil {
		_ = listener.Close()
		return nil, err
	}
	return listener, nil
}

func acceptNodePeer(ctx context.Context, listener *gateListener, want peerExpectation, probe peerProbe, deadline time.Time) (*net.UnixConn, error) {
	defer func() { _ = listener.Close() }()
	if err := listener.SetDeadline(deadline); err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = listener.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		conn, err := listener.AcceptUnix()
		if err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) {
				if ctxErr := ctx.Err(); ctxErr != nil {
					return nil, ctxErr
				}
				return nil, errors.New("node did not connect in time")
			}
			return nil, fmt.Errorf("accept node: %w", err)
		}
		if probe.checkConn(conn, want) != nil {
			_ = conn.Close()
			continue
		}
		if err := ctx.Err(); err != nil {
			_ = conn.Close()
			return nil, err
		}
		return conn, nil
	}
}
