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
)

const (
	gateLinkDir    = "/private/var/run/taskto-gate"
	gateLinkSocket = "gate.sock"
)

var errGateLink = errors.New("untrusted gate link directory")

func prepareGateLinkDir(dir string, uid, gid uint32) error {
	if err := unix.Mkdir(dir, 0700); err != nil && !errors.Is(err, unix.EEXIST) {
		return err
	}
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return errGateLink
	}
	defer func() { _ = unix.Close(fd) }()
	if err := unix.Fchown(fd, int(uid), int(gid)); err != nil {
		return err
	}
	if err := unix.Fchmod(fd, 0755); err != nil {
		return err
	}
	return checkGateLinkDir(dir, uid)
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

func listenGateLink(dir string, owner uint32) (*net.UnixListener, error) {
	if err := checkGateLinkDir(dir, owner); err != nil {
		return nil, err
	}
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

func acceptNodePeer(ctx context.Context, listener *net.UnixListener, want peerExpectation, probe peerProbe, deadline time.Time) (*net.UnixConn, error) {
	defer func() { _ = listener.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = listener.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := listener.SetDeadline(deadline); err != nil {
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
		return conn, nil
	}
}
