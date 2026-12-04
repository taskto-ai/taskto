package nodes

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type slowClosingConn struct {
	net.Conn
	reading atomic.Int32
}

func (c *slowClosingConn) Read(p []byte) (int, error) {
	c.reading.Add(1)
	defer c.reading.Add(-1)
	return c.Conn.Read(p)
}

func (c *slowClosingConn) Close() error {
	time.Sleep(100 * time.Millisecond)
	return c.Conn.Close()
}

type discardCloser struct{}

func (discardCloser) Write(p []byte) (int, error) { return len(p), nil }
func (discardCloser) Close() error                { return nil }

func TestTheGateWaitsForTheForwardingCopiesWhenThePairingPipesEndFirst(t *testing.T) {
	record := gateRecord{credential: testCredential(), server: "https://taskto.example"}
	tunnelNear, tunnelFar := net.Pipe()
	peerNear, peerFar := net.Pipe()
	defer func() { _ = tunnelFar.Close(); _ = peerFar.Close() }()
	tunnel := &slowClosingConn{Conn: tunnelNear}
	peer := &slowClosingConn{Conn: peerNear}
	dialed := make(chan struct{})
	requestRead, requestWrite := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- serveGate(peer, requestRead, discardCloser{}, nil, gateTunnel{
			load:   always(record),
			dial:   func(context.Context, gateRecord) (net.Conn, error) { close(dialed); return tunnel, nil },
			sleep:  func(context.Context, time.Duration) {},
			jitter: func(d time.Duration) time.Duration { return d },
			report: func(string) {},
			idle:   time.Hour,
		})
	}()
	<-dialed
	deadline := time.Now().Add(5 * time.Second)
	for (tunnel.reading.Load() != 1 || peer.reading.Load() != 1) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if tunnel.reading.Load() != 1 || peer.reading.Load() != 1 {
		t.Fatal("the forwarding copies did not start")
	}
	_ = requestWrite.Close()
	select {
	case err := <-done:
		if !errors.Is(err, errGateStopped) {
			t.Fatalf("got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the gate did not end")
	}
	if tunnel.reading.Load() != 0 || peer.reading.Load() != 0 {
		t.Fatalf("the gate returned while a copy still ran: tunnel %d, node %d", tunnel.reading.Load(), peer.reading.Load())
	}
}

func TestTheNodesEndOfTheLinkIsTheOnlyDescriptorTheGateKeepsAfterTheHandoff(t *testing.T) {
	pid, uid, gid := unprivilegedPeer(t)
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Close(pair[1]) }()
	if err := unix.SetsockoptInt(pair[0], unix.SOL_SOCKET, unix.SO_PASSCRED, 1); err != nil {
		t.Fatal(err)
	}
	if err := unix.SetsockoptTimeval(pair[1], unix.SOL_SOCKET, unix.SO_RCVTIMEO, &unix.Timeval{Sec: 2}); err != nil {
		t.Fatal(err)
	}
	metadata := gateMetadata{NodePID: pid, supervisorMetadata: supervisorMetadata{NodeUID: uid, NodeGID: gid}}
	err = handOffGateLink(os.NewFile(uintptr(pair[0]), "gate link"), metadata, func(peer net.Conn, _ gateMetadata) error {
		_ = peer.Close()
		var b [1]byte
		if n, err := unix.Read(pair[1], b[:]); n != 0 || err != nil {
			t.Errorf("the node did not see the end of the link after the gate closed it: %d bytes, %v", n, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestAnExchangeThatFailsClosesTheGatesSocketAndAServeStartsOnlyAfterItSucceeds(t *testing.T) {
	failed := io.ErrUnexpectedEOF
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Close(pair[1]) }()
	file := os.NewFile(uintptr(pair[0]), "gate socket")
	verify := func() (*os.File, gateMetadata, error) { return file, gateMetadata{}, nil }
	exchange := func(int, gateMetadata, time.Time) error { return failed }
	serve := func(*os.File, gateMetadata) error { t.Error("served after a failed exchange"); return nil }
	if err := gateEntryFrom(time.Now(), verify, exchange, serve); !errors.Is(err, failed) {
		t.Fatalf("got %v", err)
	}
	if err := file.Close(); err == nil {
		t.Fatal("the socket was left open after the exchange failed")
	}
}
