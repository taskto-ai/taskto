//go:build darwin

package nodes

import (
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func unixPair(t *testing.T) (*net.UnixConn, *net.UnixConn) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	var conns [2]*net.UnixConn
	for i, fd := range fds {
		file := os.NewFile(uintptr(fd), "pair")
		conn, err := net.FileConn(file)
		file.Close()
		if err != nil {
			t.Fatal(err)
		}
		conns[i] = conn.(*net.UnixConn)
		t.Cleanup(func() { conn.Close() })
	}
	return conns[0], conns[1]
}

func TestAFrameIsReadWhole(t *testing.T) {
	a, b := unixPair(t)
	if err := sendFrame(b, nodeCompatibility, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := receiveFrame("node", a, nodeCompatibility, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
}

func TestAFrameInPiecesIsReadWhole(t *testing.T) {
	a, b := unixPair(t)
	go func() {
		for _, c := range nodeCompatibility {
			_, _ = b.Write([]byte{c})
			time.Sleep(time.Millisecond)
		}
	}()
	if err := receiveFrame("node", a, nodeCompatibility, time.Now().Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
}

func TestAWrongShortSlowOrClosedFrameIsRefused(t *testing.T) {
	a, b := unixPair(t)
	_ = sendFrame(b, []byte(strings.Repeat("x", len(nodeCompatibility))), time.Now().Add(time.Second))
	if err := receiveFrame("node", a, nodeCompatibility, time.Now().Add(time.Second)); err == nil || err.Error() != "incompatible peer frame" {
		t.Fatalf("wrong: %v", err)
	}
	a, b = unixPair(t)
	_ = sendFrame(b, nodeCompatibility[:4], time.Now().Add(time.Second))
	if err := receiveFrame("node", a, nodeCompatibility, time.Now().Add(150*time.Millisecond)); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("slow: %v", err)
	}
	a, b = unixPair(t)
	_ = sendFrame(b, nodeCompatibility[:4], time.Now().Add(time.Second))
	b.Close()
	if err := receiveFrame("node", a, nodeCompatibility, time.Now().Add(time.Second)); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("closed: %v", err)
	}
	a, _ = unixPair(t)
	if err := receiveFrame("node", a, nodeCompatibility, time.Now().Add(-time.Millisecond)); err == nil {
		t.Fatal("past deadline")
	}
}

func TestDataAfterTheFrameIsRefused(t *testing.T) {
	a, b := unixPair(t)
	_ = sendFrame(b, append(append([]byte{}, nodeCompatibility...), 'x'), time.Now().Add(time.Second))
	time.Sleep(50 * time.Millisecond)
	if err := receiveFrame("node", a, nodeCompatibility, time.Now().Add(time.Second)); err == nil || !strings.Contains(err.Error(), "unexpected data") {
		t.Fatalf("%v", err)
	}
}

func sendRights(t *testing.T, conn *net.UnixConn, data []byte) int {
	t.Helper()
	pipe := make([]int, 2)
	if err := unix.Pipe(pipe); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Close(pipe[0]) })
	raw, _ := conn.SyscallConn()
	var sendErr error
	_ = raw.Control(func(fd uintptr) {
		sendErr = unix.Sendmsg(int(fd), data, unix.UnixRights(pipe[1]), nil, 0)
	})
	unix.Close(pipe[1])
	if sendErr != nil {
		t.Fatal(sendErr)
	}
	return pipe[0]
}

func TestADescriptorSentWithTheFrameIsRefusedAndClosed(t *testing.T) {
	a, b := unixPair(t)
	reader := sendRights(t, b, nodeCompatibility)
	err := receiveFrame("node", a, nodeCompatibility, time.Now().Add(time.Second))
	if !errors.Is(err, errPeerRights) {
		t.Fatalf("%v", err)
	}
	var one [1]byte
	if n, err := unix.Read(reader, one[:]); n != 0 || err != nil {
		t.Fatalf("the received descriptor stayed open: %d %v", n, err)
	}
}

func TestThePeerStreamPassesDataAndRefusesDescriptors(t *testing.T) {
	a, b := unixPair(t)
	stream := newPeerConn(a)
	_, _ = b.Write([]byte("abc"))
	buf := make([]byte, 3)
	if _, err := io.ReadFull(stream, buf); err != nil || string(buf) != "abc" {
		t.Fatalf("%q %v", buf, err)
	}
	if n, err := stream.Read(nil); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	reader := sendRights(t, b, []byte("d"))
	if _, err := stream.Read(buf); !errors.Is(err, errPeerRights) {
		t.Fatalf("%v", err)
	}
	var one [1]byte
	if n, err := unix.Read(reader, one[:]); n != 0 || err != nil {
		t.Fatalf("the received descriptor stayed open: %d %v", n, err)
	}
}
