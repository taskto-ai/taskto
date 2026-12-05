package nodes

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func peerPair(t *testing.T, pid int32, uid, gid uint32) (*peerConn, int) {
	t.Helper()
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.SetsockoptInt(pair[0], unix.SOL_SOCKET, unix.SO_PASSCRED, 1); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(pair[1]) })
	conn, err := newPeerConn(os.NewFile(uintptr(pair[0]), "peer"), pid, uid, gid)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn, pair[1]
}

func unprivilegedPeer(t *testing.T) (int32, uint32, uint32) {
	t.Helper()
	uid, gid := testIdentity()
	if uid == 0 || gid == 0 {
		t.Skip("fixture requires an unprivileged identity")
	}
	return testPID(os.Getpid()), uid, gid
}

func TestAPeerStreamDeliversWhatTheRecordedPeerSent(t *testing.T) {
	pid, uid, gid := unprivilegedPeer(t)
	conn, peer := peerPair(t, pid, uid, gid)
	if err := sendBytes(peer, []byte("hello"), time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 16)
	n, err := conn.Read(buf)
	if err != nil || string(buf[:n]) != "hello" {
		t.Fatalf("%q, %v", buf[:n], err)
	}
	if _, err := conn.Write([]byte("back")); err != nil {
		t.Fatal(err)
	}
	var b [4]byte
	if n, err := unix.Read(peer, b[:]); err != nil || string(b[:n]) != "back" {
		t.Fatalf("%q, %v", b[:n], err)
	}
	if err := unix.Shutdown(peer, unix.SHUT_WR); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Read(buf); err == nil || err.Error() != "EOF" {
		t.Fatalf("an ended peer must read as EOF: %v", err)
	}
}

func TestAPeerStreamRefusesAMessageFromAnotherIdentity(t *testing.T) {
	pid, uid, gid := unprivilegedPeer(t)
	for name, tc := range map[string]struct {
		pid      int32
		uid, gid uint32
	}{
		"pid": {pid + 1, uid, gid},
		"uid": {pid, uid + 1, gid},
		"gid": {pid, uid, gid + 1},
	} {
		t.Run(name, func(t *testing.T) {
			conn, peer := peerPair(t, tc.pid, tc.uid, tc.gid)
			if err := sendBytes(peer, []byte("x"), time.Now().Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, err := conn.Read(make([]byte, 8)); err == nil || err.Error() != "peer identity mismatch" {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestAPeerStreamRefusesAMessageFromAForkedChild(t *testing.T) {
	pid, uid, gid := unprivilegedPeer(t)
	conn, peer := peerPair(t, pid, uid, gid)
	cmd := exec.Command("/bin/sh", "-c", "printf x >&3")
	dup, err := unix.FcntlInt(uintptr(peer), unix.F_DUPFD_CLOEXEC, 3)
	if err != nil {
		t.Fatal(err)
	}
	peerEnd := os.NewFile(uintptr(dup), "peer end")
	cmd.ExtraFiles = []*os.File{peerEnd}
	runErr := cmd.Run()
	_ = peerEnd.Close()
	if runErr != nil {
		t.Fatal(runErr)
	}
	if _, err := conn.Read(make([]byte, 8)); err == nil || err.Error() != "peer identity mismatch" {
		t.Fatalf("a message from another process was delivered: %v", err)
	}
}

func receivedRightsFixture(t *testing.T, count int) (*peerConn, int, []*os.File) {
	t.Helper()
	pid, uid, gid := unprivilegedPeer(t)
	conn, peer := peerPair(t, pid, uid, gid)
	var readers []*os.File
	var fds []int
	for range count {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		readers = append(readers, r)
		fds = append(fds, int(w.Fd()))
		t.Cleanup(func() { _ = r.Close() })
		defer func() { _ = w.Close() }()
	}
	if err := unix.Sendmsg(peer, []byte("x"), unix.UnixRights(fds...), nil, unix.MSG_NOSIGNAL); err != nil {
		t.Fatal(err)
	}
	return conn, peer, readers
}

func TestAPeerStreamRefusesRightsAndClosesWhatArrived(t *testing.T) {
	for name, count := range map[string]int{"one descriptor": 1, "more than the room": frameRightsRoom + 2} {
		t.Run(name, func(t *testing.T) {
			conn, _, readers := receivedRightsFixture(t, count)
			if _, err := conn.Read(make([]byte, 8)); err == nil || err.Error() != "invalid peer message" {
				t.Fatalf("got %v", err)
			}
			for i, r := range readers {
				_ = r.SetReadDeadline(time.Now().Add(2 * time.Second))
				if n, err := r.Read(make([]byte, 1)); n != 0 || err == nil || strings.Contains(err.Error(), "i/o timeout") {
					t.Fatalf("descriptor %d was left open in the receiver: %d bytes, %v", i, n, err)
				}
			}
		})
	}
}

func TestANewPeerStreamNeedsCredentialsAndTakesTheDescriptor(t *testing.T) {
	pid, uid, gid := unprivilegedPeer(t)
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Close(pair[1]) }()
	file := os.NewFile(uintptr(pair[0]), "without credentials")
	if _, err := newPeerConn(file, pid, uid, gid); err == nil || err.Error() != "peer credentials not enabled" {
		t.Fatalf("got %v", err)
	}
	if err := file.Close(); err == nil {
		t.Fatal("the original descriptor was left open")
	}
	if _, err := newPeerConn(nil, pid, uid, gid); err == nil {
		t.Fatal("accepted no stream")
	}
	type identity struct {
		pid      int32
		uid, gid uint32
	}
	for name, id := range map[string]identity{"pid": {0, uid, gid}, "root": {pid, 0, gid}, "group": {pid, uid, 0}} {
		pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = unix.Close(pair[1]) }()
		if _, err := newPeerConn(os.NewFile(uintptr(pair[0]), name), id.pid, id.uid, id.gid); err == nil {
			t.Fatalf("accepted an invalid %s", name)
		}
	}
}

func TestAPeerStreamRefusesATruncatedMessageThatOtherwiseCarriesTheRightCredentials(t *testing.T) {
	pid, uid, gid := unprivilegedPeer(t)
	conn, _ := peerPair(t, pid, uid, gid)
	oob := unix.UnixCredentials(&unix.Ucred{Pid: pid, Uid: uid, Gid: gid})
	if err := conn.verify(oob, 0); err != nil {
		t.Fatalf("the intact message was refused: %v", err)
	}
	for name, flag := range map[string]int{"control data": unix.MSG_CTRUNC, "data": unix.MSG_TRUNC} {
		if err := conn.verify(oob, flag); err == nil || err.Error() != "invalid peer message" {
			t.Errorf("a message with truncated %s: %v", name, err)
		}
	}
}
