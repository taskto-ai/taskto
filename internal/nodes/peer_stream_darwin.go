//go:build darwin

package nodes

import "net"

type peerConn struct {
	*net.UnixConn
}

func newPeerConn(conn *net.UnixConn) *peerConn {
	return &peerConn{UnixConn: conn}
}

func (c *peerConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return readNoRights(c.UnixConn, p)
}
