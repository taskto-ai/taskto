//go:build !unix

package nodes

import (
	"errors"
	"net"
)

var ErrHomeSocketInUse = errors.New("nodes: another server already listens on the home connection socket")

func ListenHomeSocket(string) (net.Listener, error) {
	return nil, errors.New("nodes: the home connection socket needs a Unix system")
}
