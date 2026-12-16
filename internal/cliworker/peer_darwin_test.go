//go:build darwin

package cliworker

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestPeerUIDReadsTheConnectorsUID(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "pu")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	listener, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := net.Dial("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	server, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	for _, conn := range []net.Conn{client, server} {
		uid, err := peerUID(conn)
		if err != nil || uid != os.Geteuid() {
			t.Fatalf("%d %v", uid, err)
		}
	}
	if _, err := peerUID(&net.TCPConn{}); err == nil {
		t.Fatal("not a Unix socket")
	}
}
