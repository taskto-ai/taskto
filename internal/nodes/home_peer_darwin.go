//go:build darwin

package nodes

import (
	"errors"
	"net"
)

func homePeerUID(conn net.Conn) (uint32, error) {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return 0, errors.New("not a Unix socket")
	}
	return peerUID(uc)
}
