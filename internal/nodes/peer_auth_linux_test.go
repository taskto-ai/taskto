package nodes

import (
	"os"
	"os/exec"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestNodePeerAuthentication(t *testing.T) {
	if os.Getenv("TASKTO_PEER_FIXTURE") == "1" {
		if _, err := unix.Write(3, []byte{1}); err != nil {
			os.Exit(2)
		}
		os.Exit(0)
	}
	if os.Getuid() == 0 || os.Getgid() == 0 {
		t.Skip("fixture requires an unprivileged identity")
	}
	for _, mismatch := range []string{"", "pid", "uid", "gid"} {
		t.Run(mismatch, func(t *testing.T) {
			fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer unix.Close(fds[0])
			peer := os.NewFile(uintptr(fds[1]), "peer")
			defer peer.Close()
			if err := unix.SetsockoptInt(fds[0], unix.SOL_SOCKET, unix.SO_PASSCRED, 1); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(os.Args[0], "-test.run=^TestNodePeerAuthentication$")
			cmd.Env = append(os.Environ(), "TASKTO_PEER_FIXTURE=1")
			cmd.ExtraFiles = []*os.File{peer}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer cmd.Wait()
			pid, uid, gid := int32(cmd.Process.Pid), uint32(os.Getuid()), uint32(os.Getgid())
			switch mismatch {
			case "pid":
				pid++
			case "uid":
				uid++
			case "gid":
				gid++
			}
			err = authenticateNodeMessage(fds[0], pid, uid, gid, time.Now().Add(time.Second))
			if (err == nil) != (mismatch == "") {
				t.Fatalf("authentication: %v", err)
			}
		})
	}
}

func TestNodePeerAuthenticationFailsClosed(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fds[0])
	defer unix.Close(fds[1])
	if err := authenticateNodeMessage(fds[0], 1, 1, 1, time.Now().Add(time.Second)); err == nil {
		t.Fatal("accepted disabled credentials")
	}
	if err := unix.SetsockoptInt(fds[0], unix.SOL_SOCKET, unix.SO_PASSCRED, 1); err != nil {
		t.Fatal(err)
	}
	if err := authenticateNodeMessage(fds[0], 1, 1, 1, time.Now().Add(20*time.Millisecond)); err == nil {
		t.Fatal("accepted missing message")
	}
	if _, err := unix.Write(fds[1], []byte{2}); err != nil {
		t.Fatal(err)
	}
	if err := authenticateNodeMessage(fds[0], 1, 1, 1, time.Now().Add(time.Second)); err == nil {
		t.Fatal("accepted invalid message")
	}
}
