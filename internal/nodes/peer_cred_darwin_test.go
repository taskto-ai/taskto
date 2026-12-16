//go:build darwin

package nodes

import (
	"net"
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

func TestHomePeerUIDReadsTheConnectorsUID(t *testing.T) {
	a, b := unixPair(t)
	for _, c := range []net.Conn{a, b} {
		uid, err := homePeerUID(c)
		if err != nil || uid != testUID() {
			t.Fatalf("%d %v", uid, err)
		}
	}
	if _, err := homePeerUID(&net.TCPConn{}); err == nil {
		t.Fatal("not a Unix socket")
	}
}

func TestAnInheritedPairIsCheckedAgainstItsCreator(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fds[0])
	defer unix.Close(fds[1])
	creator := testUID()
	if err := verifyInheritedPair(fds[0], creator); err != nil {
		t.Fatal(err)
	}
	if err := verifyInheritedPair(fds[0], creator+1); err == nil {
		t.Fatal("a pair made by another account passed")
	}
	if err := verifyInheritedPair(fds[0], 0); err == nil {
		t.Fatal("a pair not made by root passed as root's")
	}
	dgram, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(dgram[0])
	defer unix.Close(dgram[1])
	if err := verifyInheritedPair(dgram[0], creator); err == nil {
		t.Fatal("a datagram socket passed")
	}
	tcp, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(tcp)
	if err := verifyInheritedPair(tcp, creator); err == nil {
		t.Fatal("an inet socket passed")
	}
	pipe := make([]int, 2)
	if err := unix.Pipe(pipe); err != nil {
		t.Fatal(err)
	}
	defer unix.Close(pipe[0])
	defer unix.Close(pipe[1])
	if err := verifyInheritedPair(pipe[0], creator); err == nil {
		t.Fatal("a pipe passed")
	}
	if err := verifyInheritedPair(-1, creator); err == nil {
		t.Fatal("no descriptor passed")
	}
}

func TestTheSupervisorsPairIsClosedOnExec(t *testing.T) {
	ipc, err := newSupervisorIPC()
	if err != nil {
		t.Fatal(err)
	}
	defer ipc.close()
	for name, file := range map[string]*os.File{"supervisor": ipc.supervisorSocket, "node": ipc.nodeSocket} {
		flags, err := unix.FcntlInt(file.Fd(), unix.F_GETFD, 0)
		if err != nil || flags&unix.FD_CLOEXEC == 0 {
			t.Errorf("%s end is inherited by a child: %v", name, err)
		}
		if err := verifyInheritedPair(int(file.Fd()), testUID()); err != nil {
			t.Errorf("%s end: %v", name, err)
		}
	}
}
