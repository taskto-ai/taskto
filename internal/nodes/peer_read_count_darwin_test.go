//go:build darwin

package nodes

import (
	"net"
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

func unconnectedUnixConn(t *testing.T) *net.UnixConn {
	t.Helper()
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	file := os.NewFile(uintptr(fd), "unconnected")
	defer file.Close()
	conn, err := net.FileConn(file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		t.Fatalf("not a unix connection: %T", conn)
	}
	return unixConn
}

func TestAFailedReceiveOnTheLinkCountsNoBytes(t *testing.T) {
	conn := newPeerConn(unconnectedUnixConn(t))
	n, err := conn.Read(make([]byte, 16))
	if err == nil {
		t.Fatal("a read of an unconnected socket succeeded")
	}
	if n != 0 {
		t.Fatalf("a failed read counted %d bytes", n)
	}
}
