//go:build darwin

package nodes

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"

	"taskto.ai/taskto/internal/cliworker"
)

const (
	nodeAckByte   byte = 1
	nodeLinkRetry      = 50 * time.Millisecond
)

var (
	errNodeLinkUntrusted = errors.New("untrusted gate link")
	errNodeLinkClaimed   = errors.New("node link already claimed")
	errNodeLinkPeer      = errors.New("the gate link's peer is not the gate")
)

var claimedNodeLink atomic.Bool

type nodeGateDial struct {
	dir       string
	own       uint32
	gate      linkGateFunc
	idLow     uint32
	idHigh    uint32
	ancestors func(dir string, gate linkGate) error
	probe     peerProbe
	claimed   *atomic.Bool
}

func productionNodeGateDial() nodeGateDial {
	return nodeGateDial{
		dir:       gateLinkDir,
		own:       uint32(os.Getuid() & math.MaxInt32),
		gate:      systemLinkGate,
		idLow:     nodeGateIDLow,
		idHigh:    nodeGateIDHigh,
		ancestors: checkRootAncestors,
		probe:     systemPeerProbe,
		claimed:   &claimedNodeLink,
	}
}

func checkRootAncestors(dir string, gate linkGate) error {
	return walkAncestors(dir, gate, "/", func(uid uint32) bool { return uid == 0 }, cliworker.PathWritableByACL)
}

func walkAncestors(dir string, gate linkGate, top string, owner func(uid uint32) bool, writableByACL func(path string) (bool, error)) error {
	for path := filepath.Dir(dir); ; path = filepath.Dir(path) {
		var st unix.Stat_t
		if err := unix.Lstat(path, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || !owner(st.Uid) {
			return errNodeLinkUntrusted
		}
		if st.Mode&unix.S_IWOTH != 0 || (st.Mode&unix.S_IWGRP != 0 && (st.Gid > 1 || gate.writesAncestor(st.Gid))) {
			return errNodeLinkUntrusted
		}
		if writable, err := writableByACL(path); err != nil || writable {
			return errNodeLinkUntrusted
		}
		if path == top {
			return nil
		}
	}
}

func (g nodeGateDial) resolveGate(ctx context.Context, deadline time.Time) (linkGate, error) {
	if g.gate == nil {
		return linkGate{}, errNodeLinkUntrusted
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	gate, err := g.gate(ctx)
	if err != nil {
		return linkGate{}, errors.Join(errNodeLinkUntrusted, err)
	}
	if err := gate.trusted(g.own, g.idLow, g.idHigh); err != nil {
		return linkGate{}, err
	}
	return gate, nil
}

func (g nodeGateDial) trustedOwner(gate linkGate) (uint32, error) {
	if !filepath.IsAbs(g.dir) || filepath.Clean(g.dir) != g.dir {
		return 0, errNodeLinkUntrusted
	}
	if err := g.ancestors(g.dir, gate); err != nil {
		return 0, err
	}
	var st unix.Stat_t
	if err := unix.Lstat(g.dir, &st); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return 0, err
		}
		return 0, errNodeLinkUntrusted
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != gate.UID || st.Mode&07777 != 0755 {
		return 0, errNodeLinkUntrusted
	}
	owner := st.Uid
	if err := unix.Lstat(filepath.Join(g.dir, gateLinkSocket), &st); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return 0, err
		}
		return 0, errNodeLinkUntrusted
	}
	if st.Mode&unix.S_IFMT != unix.S_IFSOCK || st.Uid != owner {
		return 0, errNodeLinkUntrusted
	}
	return owner, nil
}

func (p peerProbe) checkGate(fd int, owner uint32) error {
	uid, err := p.uid(fd)
	if err != nil || uid != owner {
		return fmt.Errorf("%w: uid", errNodeLinkPeer)
	}
	first, err := p.pid(fd)
	if err != nil || first == int32(os.Getpid()&math.MaxInt32) {
		return fmt.Errorf("%w: pid", errNodeLinkPeer)
	}
	token, err := p.token(fd)
	if err != nil || token.PID != first || token.EUID != owner {
		return fmt.Errorf("%w: process generation", errNodeLinkPeer)
	}
	if _, err := p.start(first); err != nil {
		return fmt.Errorf("%w: start time", errNodeLinkPeer)
	}
	second, err := p.pid(fd)
	if err != nil || second != first {
		return fmt.Errorf("%w: pid changed or peer gone", errNodeLinkPeer)
	}
	return nil
}

func protectLinkDescriptor(conn *net.UnixConn, owner uint32, probe peerProbe) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var verdict error
	if err := raw.Control(func(fd uintptr) {
		flags, e := unix.FcntlInt(fd, unix.F_GETFD, 0)
		if e == nil {
			_, e = unix.FcntlInt(fd, unix.F_SETFD, flags|unix.FD_CLOEXEC)
		}
		if e == nil {
			flags, e = unix.FcntlInt(fd, unix.F_GETFD, 0)
		}
		if e != nil || flags&unix.FD_CLOEXEC == 0 {
			verdict = errors.Join(errNodeLinkUntrusted, e)
			return
		}
		verdict = probe.checkGate(int(fd), owner)
	}); err != nil {
		return err
	}
	return verdict
}

func (g nodeGateDial) attempt(ctx context.Context, gate linkGate, deadline time.Time) (*net.UnixConn, error) {
	owner, err := g.trustedOwner(gate)
	if err != nil {
		return nil, err
	}
	dialed, err := (&net.Dialer{Deadline: deadline}).DialContext(ctx, "unix", filepath.Join(g.dir, gateLinkSocket))
	if err != nil {
		return nil, err
	}
	conn, ok := dialed.(*net.UnixConn)
	if !ok {
		_ = dialed.Close()
		return nil, errNodeLinkUntrusted
	}
	if err := protectLinkDescriptor(conn, owner, g.probe); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

func (g nodeGateDial) connect(ctx context.Context, deadline time.Time) (*net.UnixConn, error) {
	gate, err := g.resolveGate(ctx, deadline)
	if err != nil {
		return nil, err
	}
	for {
		conn, err := g.attempt(ctx, gate, deadline)
		if err == nil {
			return conn, nil
		}
		if errors.Is(err, errNodeLinkUntrusted) {
			return nil, err
		}
		if !time.Now().Add(nodeLinkRetry).Before(deadline) {
			return nil, fmt.Errorf("the gate did not answer in time: %w", err)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(nodeLinkRetry):
		}
	}
}

func NodeEntry() error { return NodeEntryWith(NodeOptions{}) }

func NodeEntryWith(opts NodeOptions) error {
	if err := restrictNodeEnvironment(); err != nil {
		return err
	}
	if err := refuseRoot(); err != nil {
		return err
	}
	return enterNode(productionNodeGateDial(), protectAfterPrivilegeCheck, opts)
}

func enterNode(link nodeGateDial, protect func() error, opts NodeOptions) error {
	if !link.claimed.CompareAndSwap(false, true) {
		return errNodeLinkClaimed
	}
	if err := protect(); err != nil {
		return err
	}
	ctx := context.Background()
	deadline := time.Now().Add(nodeHandshakeTimeout)
	conn, err := link.connect(ctx, deadline)
	if err != nil {
		return err
	}
	opts.watchSignals = true
	return runNodeLink(ctx, opts, conn, deadline)
}

func runNodeLink(ctx context.Context, opts NodeOptions, conn *net.UnixConn, deadline time.Time) error {
	if err := nodeLinkHandshake(conn, deadline); err != nil {
		_ = conn.Close()
		return err
	}
	return serveHandshaken(ctx, opts, newPeerConn(conn))
}

func nodeLinkHandshake(conn *net.UnixConn, deadline time.Time) error {
	if err := sendFrame(conn, nodeCompatibility, deadline); err != nil {
		return fmt.Errorf("send node compatibility: %w", err)
	}
	if err := receiveFrame("gate", conn, gateCompatibility, deadline); err != nil {
		return err
	}
	if err := sendFrame(conn, []byte{nodeAckByte}, deadline); err != nil {
		return fmt.Errorf("send node acknowledgement: %w", err)
	}
	return conn.SetDeadline(time.Time{})
}
