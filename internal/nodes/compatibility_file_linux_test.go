package nodes

import (
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestCompatibleHandoffOwnership(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	node := os.NewFile(uintptr(fds[0]), "node")
	gate := os.NewFile(uintptr(fds[1]), "gate")
	result := make(chan error, 1)
	go func() {
		conn, err := CompatibleHandoff(gate, false, time.Now().Add(time.Second))
		if err == nil {
			_, err = conn.Write([]byte("ok"))
			_ = conn.Close()
		}
		result <- err
	}()
	conn, err := CompatibleHandoff(node, true, time.Now().Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := node.Stat(); err == nil {
		t.Fatal("original node descriptor remains open")
	}
	var b [2]byte
	if _, err := io.ReadFull(conn, b[:]); err != nil || string(b[:]) != "ok" {
		t.Fatalf("traffic: %q, %v", b, err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if _, err := gate.Stat(); err == nil {
		t.Fatal("original gate descriptor remains open")
	}
}

func TestCompatibleHandoffFailureClosesDescriptors(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	file := os.NewFile(uintptr(fds[0]), "node")
	peerFile := os.NewFile(uintptr(fds[1]), "peer")
	peer, err := net.FileConn(peerFile)
	closeErr := peerFile.Close()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if closeErr != nil {
		t.Fatal(closeErr)
	}
	if err := peer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := CompatibleHandoff(file, true, time.Now().Add(20*time.Millisecond)); err == nil {
		t.Fatal("accepted silent peer")
	}
	if _, err := file.Stat(); err == nil {
		t.Fatal("original descriptor remains open")
	}
	b := make([]byte, len(nodeCompatibility)+1)
	n, err := io.ReadFull(peer, b)
	if n != len(nodeCompatibility) || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("peer did not see closure: %d, %v", n, err)
	}
}
