package nodes

import (
	"errors"
	"fmt"
	"net"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

type peerConn struct {
	conn     *net.UnixConn
	pid      int32
	uid, gid uint32
}

func newPeerConn(file *os.File, pid int32, uid, gid uint32) (*peerConn, error) {
	if file == nil || pid <= 0 || uid == 0 || gid == 0 || uid == ^uint32(0) || gid == ^uint32(0) {
		return nil, errors.New("invalid peer stream")
	}
	conn, err := net.FileConn(file)
	closeErr := file.Close()
	if err != nil {
		return nil, fmt.Errorf("open peer stream: %w", err)
	}
	unixConn, ok := conn.(*net.UnixConn)
	if !ok || closeErr != nil {
		_ = conn.Close()
		return nil, errors.New("invalid peer stream")
	}
	raw, err := unixConn.SyscallConn()
	if err != nil {
		_ = conn.Close()
		return nil, errors.New("invalid peer stream")
	}
	var enabled int
	var optErr error
	if err := raw.Control(func(fd uintptr) { enabled, optErr = unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_PASSCRED) }); err != nil || optErr != nil || enabled != 1 {
		_ = conn.Close()
		return nil, errors.New("peer credentials not enabled")
	}
	return &peerConn{conn: unixConn, pid: pid, uid: uid, gid: gid}, nil
}

func (c *peerConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	oob := make([]byte, unix.CmsgSpace(unix.SizeofUcred)+unix.CmsgSpace(4*frameRightsRoom))
	n, oobn, flags, _, err := c.conn.ReadMsgUnix(p, oob)
	verdict := c.verify(oob[:oobn], flags)
	if err != nil {
		return 0, err
	}
	if verdict != nil {
		return 0, verdict
	}
	return n, nil
}

func (c *peerConn) verify(oob []byte, flags int) error {
	messages, parseErr := unix.ParseSocketControlMessage(oob)
	closeReceivedRights(messages)
	if flags&(unix.MSG_CTRUNC|unix.MSG_TRUNC) != 0 || parseErr != nil || len(messages) != 1 {
		return errors.New("invalid peer message")
	}
	cred, err := unix.ParseUnixCredentials(&messages[0])
	if err != nil || cred.Pid != c.pid || cred.Uid != c.uid || cred.Gid != c.gid {
		return errors.New("peer identity mismatch")
	}
	return nil
}

func (c *peerConn) Write(p []byte) (int, error)        { return c.conn.Write(p) }
func (c *peerConn) Close() error                       { return c.conn.Close() }
func (c *peerConn) LocalAddr() net.Addr                { return c.conn.LocalAddr() }
func (c *peerConn) RemoteAddr() net.Addr               { return c.conn.RemoteAddr() }
func (c *peerConn) SetDeadline(t time.Time) error      { return c.conn.SetDeadline(t) }
func (c *peerConn) SetReadDeadline(t time.Time) error  { return c.conn.SetReadDeadline(t) }
func (c *peerConn) SetWriteDeadline(t time.Time) error { return c.conn.SetWriteDeadline(t) }
