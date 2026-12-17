//go:build darwin

package nodes

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const (
	rightsFDsEnv      = "TASKTO_TEST_RIGHTS_FDS"
	rightsWindow      = 150 * time.Millisecond
	rightsFirstHigher = 100
	rightsInMessage   = 8
	rightsLeaked      = 5
)

func TestRightsDescriptorHelper(t *testing.T) {
	text := os.Getenv(rightsFDsEnv)
	if text == "" {
		t.Skip("helper process")
	}
	for _, field := range strings.Split(text, ",") {
		fd, err := strconv.Atoi(field)
		if err != nil {
			os.Exit(2)
		}
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err == nil {
			os.Exit(rightsLeaked)
		}
	}
	os.Exit(0)
}

func reserveLowDescriptors(t *testing.T) {
	t.Helper()
	var held []*os.File
	t.Cleanup(func() {
		for _, f := range held {
			_ = f.Close()
		}
	})
	for {
		f, err := os.Open(os.DevNull)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, f)
		if f.Fd() >= rightsFirstHigher {
			return
		}
	}
}

func sendSpareRights(t *testing.T, conn *net.UnixConn) {
	t.Helper()
	var spare []int
	for range rightsInMessage {
		f, err := os.Open(os.DevNull)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		spare = append(spare, int(f.Fd()))
	}
	if _, _, err := conn.WriteMsgUnix([]byte{1}, unix.UnixRights(spare...), nil); err != nil {
		t.Fatal(err)
	}
}

func childSeesDescriptors(t *testing.T, fds []int) int {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, len(fds))
	for i, fd := range fds {
		names[i] = strconv.Itoa(fd)
	}
	cmd := exec.Command(self, "-test.run=^TestRightsDescriptorHelper$")
	cmd.Env = append(os.Environ(), rightsFDsEnv+"="+strings.Join(names, ","))
	err = cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	if err != nil {
		t.Fatal(err)
	}
	return 0
}

func forkWhileReceiving(t *testing.T, receive func(conn *net.UnixConn)) int {
	t.Helper()
	reserveLowDescriptors(t)
	receiver, sender := unixPair(t)
	sendSpareRights(t, sender)
	entered := make(chan []int, 1)
	previous := rightsReceivedHook
	rightsReceivedHook = func(fds []int) {
		entered <- append([]int(nil), fds...)
		time.Sleep(rightsWindow)
	}
	var done sync.WaitGroup
	done.Add(1)
	go func() {
		defer done.Done()
		receive(receiver)
	}()
	var code int
	select {
	case fds := <-entered:
		if len(fds) != rightsInMessage {
			t.Errorf("%d descriptors arrived, not %d", len(fds), rightsInMessage)
		}
		code = childSeesDescriptors(t, fds)
	case <-time.After(10 * time.Second):
		t.Error("the receive never saw the descriptors")
	}
	done.Wait()
	rightsReceivedHook = previous
	return code
}

func TestDescriptorsReceivedFromAPeerNeverReachAChildStartedAtTheSameTime(t *testing.T) {
	for range 3 {
		code := forkWhileReceiving(t, func(conn *net.UnixConn) {
			var b [1]byte
			if _, err := readNoRights(conn, b[:]); !errors.Is(err, errPeerRights) {
				t.Errorf("%v", err)
			}
		})
		if code != 0 {
			t.Fatalf("a child started while descriptors were being received held one of them: exit %d", code)
		}
	}
}

func TestAReceiveThatDoesNotHoldTheForkLockLeaksToAChildAsTheControl(t *testing.T) {
	code := forkWhileReceiving(t, func(conn *net.UnixConn) {
		raw, err := conn.SyscallConn()
		if err != nil {
			t.Error(err)
			return
		}
		oob := make([]byte, unix.CmsgSpace(4*frameRightsRoom))
		var fds []int
		if err := raw.Read(func(fd uintptr) bool {
			var b [1]byte
			_, oobn, _, _, err := unix.Recvmsg(int(fd), b[:], oob, 0)
			if err == unix.EAGAIN {
				return false
			}
			fds = receivedRights(oob[:oobn])
			rightsReceivedHook(fds)
			for _, received := range fds {
				_ = unix.Close(received)
			}
			return true
		}); err != nil {
			t.Error(err)
		}
	})
	if code != rightsLeaked {
		t.Fatalf("the control did not leak, so the check proves nothing: exit %d", code)
	}
}

func TestAPeerThatSendsDescriptorsIsRefusedAndTheyAreClosed(t *testing.T) {
	receiver, sender := unixPair(t)
	sendSpareRights(t, sender)
	var b [1]byte
	if _, err := readNoRights(receiver, b[:]); !errors.Is(err, errPeerRights) {
		t.Fatalf("%v", err)
	}
	if _, err := sender.Write([]byte{2}); err != nil {
		t.Fatal(err)
	}
	if n, err := readNoRights(receiver, b[:]); n != 1 || err != nil || b[0] != 2 {
		t.Fatalf("a plain byte after the refusal: %d %v", n, err)
	}
}
