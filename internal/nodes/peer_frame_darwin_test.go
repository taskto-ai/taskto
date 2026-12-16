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

func sendRights(t *testing.T, conn *net.UnixConn, data []byte, count int) []int {
	t.Helper()
	var readers, writers []int
	for range count {
		pipe := make([]int, 2)
		if err := unix.Pipe(pipe); err != nil {
			t.Fatal(err)
		}
		readers = append(readers, pipe[0])
		writers = append(writers, pipe[1])
	}
	t.Cleanup(func() {
		for _, fd := range readers {
			_ = unix.Close(fd)
		}
	})
	raw, _ := conn.SyscallConn()
	var sendErr error
	_ = raw.Control(func(fd uintptr) {
		sendErr = unix.Sendmsg(int(fd), data, unix.UnixRights(writers...), nil, 0)
	})
	for _, fd := range writers {
		_ = unix.Close(fd)
	}
	if sendErr != nil {
		t.Fatal(sendErr)
	}
	return readers
}

func assertAllClosed(t *testing.T, readers []int) {
	t.Helper()
	for _, fd := range readers {
		if err := unix.SetNonblock(fd, true); err != nil {
			t.Fatal(err)
		}
		var one [1]byte
		if n, err := unix.Read(fd, one[:]); n != 0 || err != nil {
			t.Fatalf("a received descriptor stayed open: %d %v", n, err)
		}
	}
}

func TestDescriptorsSentWithTheFrameAreRefusedAndAllClosed(t *testing.T) {
	for _, count := range []int{1, 8, 9, 200} {
		a, b := unixPair(t)
		readers := sendRights(t, b, nodeCompatibility, count)
		err := receiveFrame("node", a, nodeCompatibility, time.Now().Add(time.Second))
		if !errors.Is(err, errPeerRights) {
			t.Fatalf("%d: %v", count, err)
		}
		assertAllClosed(t, readers)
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
	for _, count := range []int{1, 8, 9, 200} {
		readers := sendRights(t, b, []byte("d"), count)
		if _, err := stream.Read(buf); !errors.Is(err, errPeerRights) {
			t.Fatalf("%d: %v", count, err)
		}
		assertAllClosed(t, readers)
	}
}
