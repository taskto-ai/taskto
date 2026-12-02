package nodes

import (
	"errors"
	"io"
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
	peer := os.NewFile(uintptr(fds[1]), "peer")
	defer peer.Close()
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
