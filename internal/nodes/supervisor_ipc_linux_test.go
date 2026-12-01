package nodes

import (
	"errors"

	"io"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestSupervisorIPCExchangeAndCloseOnExec(t *testing.T) {
	ipc, err := newSupervisorIPC()
	if err != nil {
		t.Fatal(err)
	}
	defer ipc.close()
	for _, file := range []*os.File{ipc.supervisorSocket, ipc.nodeSocket, ipc.readinessReader, ipc.readinessWriter} {
		flags, err := unix.FcntlInt(file.Fd(), unix.F_GETFD, 0)
		if err != nil || flags&unix.FD_CLOEXEC == 0 {
			t.Fatalf("%s: close-on-exec flags %d: %v", file.Name(), flags, err)
		}
	}
	if _, err := ipc.supervisorSocket.WriteString("fixture"); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len("fixture"))
	if _, err := io.ReadFull(ipc.nodeSocket, buf); err != nil || string(buf) != "fixture" {
		t.Fatalf("socket exchange: %q, %v", buf, err)
	}
	if err := signalNodeReady(ipc.readinessWriter, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := awaitNodeReady(ipc.readinessReader, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
}

func TestSupervisorIPCCleansUpPartialFailure(t *testing.T) {
	failure := errors.New("fixture failure")
	var reader, writer *os.File
	var socketFDs [2]int
	ipc, err := newSupervisorIPCWith(func(domain, kind, protocol int) ([2]int, error) {
		var err error
		socketFDs, err = unix.Socketpair(domain, kind, protocol)
		return socketFDs, err
	}, func() (*os.File, *os.File, error) {
		var err error
		reader, writer, err = os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		return reader, writer, failure
	})
	if ipc != nil || !errors.Is(err, failure) {
		t.Fatalf("got %v, %v", ipc, err)
	}
	for _, fd := range socketFDs {
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); !errors.Is(err, unix.EBADF) {
			t.Fatalf("socket fd %d remains open: %v", fd, err)
		}
	}
	for _, file := range []*os.File{reader, writer} {
		if _, err := file.Stat(); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("%s remains open: %v", file.Name(), err)
		}
	}
}
