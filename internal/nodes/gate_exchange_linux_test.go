package nodes

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func untracedNode(int32, time.Time) error { return nil }

type fdReader struct{ fd int }

func (r *fdReader) Read(p []byte) (int, error) {
	for {
		n, err := unix.Read(r.fd, p)
		if err == unix.EINTR {
			continue
		}
		if n < 0 {
			n = 0
		}
		if n == 0 && err == nil {
			return 0, io.EOF
		}
		return n, err
	}
}

func newExchangePair(t *testing.T, passcred bool) (gate, node int) {
	t.Helper()
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	if passcred {
		if err := unix.SetsockoptInt(pair[0], unix.SOL_SOCKET, unix.SO_PASSCRED, 1); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = unix.Close(pair[0]); _ = unix.Close(pair[1]) })
	return pair[0], pair[1]
}

func TestGateExchangeEndsOnlyAfterTheNodesAcknowledgement(t *testing.T) {
	uid, gid := testIdentity()
	if uid == 0 || gid == 0 {
		t.Skip("fixture requires an unprivileged identity")
	}
	for _, tc := range []struct {
		name string
		end  func(t *testing.T, node int)
		want string
	}{
		{"acknowledgement", func(t *testing.T, node int) {
			if err := sendAuthByte(node, nodeAuthByte, time.Now().Add(5*time.Second)); err != nil {
				t.Fatal(err)
			}
		}, ""},
		{"close without it", func(t *testing.T, node int) {
			if err := unix.Close(node); err != nil {
				t.Fatal(err)
			}
		}, "invalid node authentication message"},
		{"the gate's own byte", func(t *testing.T, node int) {
			if err := sendAuthByte(node, gateAuthByte, time.Now().Add(5*time.Second)); err != nil {
				t.Fatal(err)
			}
		}, "invalid node authentication message"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gate, node := newExchangePair(t, true)
			metadata := gateMetadata{supervisorMetadata: supervisorMetadata{NodeUID: uid, NodeGID: gid}, NodePID: testPID(os.Getpid())}
			done := make(chan error, 1)
			go func() { done <- runGateExchange(gate, metadata, time.Now().Add(5*time.Second), untracedNode) }()
			if err := unix.SetsockoptTimeval(node, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &unix.Timeval{Sec: 2}); err != nil {
				t.Fatal(err)
			}
			fail := func(format string, args ...any) {
				t.Helper()
				select {
				case err := <-done:
					t.Fatalf(format+"; the gate ended with: %v", append(args, err)...)
				default:
					t.Fatalf(format, args...)
				}
			}
			if err := sendAuthByte(node, nodeAuthByte, time.Now().Add(5*time.Second)); err != nil {
				t.Fatal(err)
			}
			var b [1]byte
			if n, err := io.ReadFull(&fdReader{node}, b[:]); err != nil || n != 1 || b[0] != gateAuthByte {
				fail("gate reply: %d bytes, %v, %v", n, b[0], err)
			}
			if err := sendBytes(node, nodeCompatibility, time.Now().Add(5*time.Second)); err != nil {
				t.Fatal(err)
			}
			reply := make([]byte, len(gateCompatibility))
			if n, err := io.ReadFull(&fdReader{node}, reply); err != nil || n != len(reply) || !bytes.Equal(reply, gateCompatibility) {
				fail("gate compatibility: %q, %v", reply, err)
			}
			select {
			case err := <-done:
				t.Fatalf("gate ended before the node acknowledged: %v", err)
			case <-time.After(300 * time.Millisecond):
			}
			tc.end(t, node)
			select {
			case err := <-done:
				if tc.want == "" && err != nil {
					t.Fatal(err)
				}
				if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
					t.Fatalf("got %v, want %s", err, tc.want)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("gate did not end")
			}
		})
	}
}

func TestGateRefusesAnAcknowledgementFromAnotherProcess(t *testing.T) {
	uid, gid := testIdentity()
	if uid == 0 || gid == 0 {
		t.Skip("fixture requires an unprivileged identity")
	}
	gate, node := newExchangePair(t, true)
	cmd := exec.Command("/bin/sh", "-c", "printf '\\001' >&3")
	dup, err := unix.FcntlInt(uintptr(node), unix.F_DUPFD_CLOEXEC, 3)
	if err != nil {
		t.Fatal(err)
	}
	nodeEnd := os.NewFile(uintptr(dup), "node end")
	cmd.ExtraFiles = []*os.File{nodeEnd}
	runErr := cmd.Run()
	_ = nodeEnd.Close()
	if runErr != nil {
		t.Fatal(runErr)
	}
	err = authenticateNodeMessage(gate, testPID(os.Getpid()), uid, gid, time.Now().Add(2*time.Second))
	if err == nil || err.Error() != "node identity mismatch" {
		t.Fatalf("got %v", err)
	}
}

func TestGateExchangeBoundsTheWaitForTheAcknowledgement(t *testing.T) {
	uid, gid := testIdentity()
	if uid == 0 || gid == 0 {
		t.Skip("fixture requires an unprivileged identity")
	}
	gate, _ := newExchangePair(t, true)
	start := time.Now()
	err := authenticateNodeMessage(gate, testPID(os.Getpid()), uid, gid, time.Now().Add(150*time.Millisecond))
	if err == nil || err.Error() != "node authentication timed out" {
		t.Fatalf("got %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("wait was not bounded")
	}
}

func TestAuthByteSendIsBoundedByTheDeadline(t *testing.T) {
	gate, node := newExchangePair(t, false)
	if err := unix.SetsockoptInt(node, unix.SOL_SOCKET, unix.SO_SNDBUF, 4096); err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, 4096)
	for {
		if _, err := unix.SendmsgN(node, chunk, nil, nil, unix.MSG_DONTWAIT|unix.MSG_NOSIGNAL); err != nil {
			if !errors.Is(err, unix.EAGAIN) {
				t.Fatal(err)
			}
			break
		}
	}
	done := make(chan error, 1)
	go func() { done <- sendAuthByte(node, nodeAuthByte, time.Now().Add(100*time.Millisecond)) }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("got %v", err)
		}
	case <-time.After(2 * time.Second):
		_ = unix.Shutdown(gate, unix.SHUT_RDWR)
		t.Fatal("send outlasted its deadline")
	}
}

func TestAuthByteIsNotSentAfterTheDeadline(t *testing.T) {
	gate, node := newExchangePair(t, false)
	if err := sendAuthByte(node, nodeAuthByte, time.Now().Add(-time.Millisecond)); err == nil {
		t.Fatal("sent after the deadline")
	}
	var b [1]byte
	if n, _, err := unix.Recvfrom(gate, b[:], unix.MSG_DONTWAIT); !errors.Is(err, unix.EAGAIN) {
		t.Fatalf("a byte arrived: %d, %v", n, err)
	}
}

func TestNodeEntryClosesItsDescriptorsWhenItsOwnIdentityIsRefused(t *testing.T) {
	_, nodeFD := newExchangePair(t, true)
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	socketFD, err := unix.Dup(nodeFD)
	if err != nil {
		t.Fatal(err)
	}
	socket := os.NewFile(uintptr(socketFD), "node socket")
	refused := errors.New("invalid node identity")
	err = runNodeEntry(socket, reader, func() (gateIdentity, error) { return gateIdentity{}, refused }, time.Now().Add(time.Second))
	if !errors.Is(err, refused) {
		t.Fatalf("got %v", err)
	}
	for name, file := range map[string]*os.File{"socket": socket, "identity": reader} {
		if err := file.Close(); !errors.Is(err, os.ErrClosed) {
			t.Errorf("%s left open: %v", name, err)
		}
	}
}

func TestGateWaitsAtLeastAsLongAsTheNodeDoes(t *testing.T) {
	gate, node := gateExchangeTimeout, nodeHandshakeTimeout
	if gate < node {
		t.Fatalf("the gate's exchange ends after %v, before the node's deadline of %v", gate, node)
	}
}

func TestGateExchangeRefusesAnAcknowledgementAfterItsDeadline(t *testing.T) {
	uid, gid := testIdentity()
	if uid == 0 || gid == 0 {
		t.Skip("fixture requires an unprivileged identity")
	}
	for range 30 {
		gate, node := newExchangePair(t, true)
		deadline := time.Now().Add(20 * time.Millisecond)
		go func() {
			time.Sleep(time.Until(deadline) + 100*time.Microsecond)
			_ = sendAuthByte(node, nodeAuthByte, time.Now().Add(time.Second))
		}()
		if err := authenticateNodeMessage(gate, testPID(os.Getpid()), uid, gid, deadline); err == nil {
			t.Fatal("accepted an acknowledgement after the deadline")
		}
	}
}

func TestGateIdentityIsNotAcceptedAfterItsDeadline(t *testing.T) {
	frame, err := gateIdentity{PID: 4242, UID: 12345, GID: 12346}.encode()
	if err != nil {
		t.Fatal(err)
	}
	for range 30 {
		reader, writer, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(20 * time.Millisecond)
		if _, err := writer.Write(frame); err != nil {
			t.Fatal(err)
		}
		go func() {
			time.Sleep(time.Until(deadline) + 100*time.Microsecond)
			_ = writer.Close()
		}()
		_, err = readGateIdentity(int(reader.Fd()), deadline)
		_ = reader.Close()
		if err == nil {
			t.Fatal("accepted a frame whose end came after the deadline")
		}
	}
}
