package nodes

import (
	"math"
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
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, mismatch := range []string{"match", "pid", "uid", "gid"} {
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
			cmd := exec.CommandContext(t.Context(), binary, "-test.run=^TestNodePeerAuthentication$")
			cmd.Env = append(os.Environ(), "TASKTO_PEER_FIXTURE=1")
			cmd.ExtraFiles = []*os.File{peer}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := cmd.Wait(); err != nil {
					t.Errorf("peer fixture: %v", err)
				}
			}()
			nodePID := cmd.Process.Pid
			if nodePID <= 0 || nodePID >= math.MaxInt32 {
				t.Errorf("invalid fixture PID %d", nodePID)
				return
			}
			nodeUID := int64(os.Getuid()) & math.MaxUint32
			nodeGID := int64(os.Getgid()) & math.MaxUint32
			if nodeUID <= 0 || nodeUID >= math.MaxUint32 || nodeGID <= 0 || nodeGID >= math.MaxUint32 {
				t.Errorf("invalid fixture user or group ID")
				return
			}
			pid, uid, gid := int32(nodePID), uint32(nodeUID), uint32(nodeGID)
			switch mismatch {
			case "pid":
				pid++
			case "uid":
				uid = 1 + uid%2
			case "gid":
				gid = 1 + gid%2
			}
			err = authenticateNodeMessage(fds[0], pid, uid, gid, time.Now().Add(time.Second))
			if (mismatch == "match" && err != nil) || (mismatch != "match" && (err == nil || err.Error() != "node identity mismatch")) {
				t.Fatalf("authentication: %v", err)
			}
		})
	}
}

func TestNodePeerAuthenticationFailsClosed(t *testing.T) {
	if err := authenticateNodeMessage(-1, 1, 1, 1, time.Now().Add(time.Second)); err == nil {
		t.Fatal("accepted an invalid socket descriptor")
	}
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
	if err := authenticateNodeMessage(fds[0], 1, 1, 1, time.Now().Add(time.Second)); err == nil || err.Error() != "invalid node authentication message" {
		t.Fatalf("invalid message: %v", err)
	}
}
