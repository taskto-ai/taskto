//go:build !linux && !darwin

package nodes

import (
	"errors"
	"net"
)

func homePeerUID(net.Conn) (uint32, error) {
	return 0, errors.New("peer credentials are only read on Linux")
}
