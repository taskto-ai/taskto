package nodes

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestGateRuntimeGuards(t *testing.T) {
	if mode := os.Getenv("TASKTO_GATE_GUARD_CHILD"); mode != "" {
		if mode == "verify" {
			want := os.Getenv("TASKTO_GATE_GUARD_ERROR")
			_, _, err := verifiedGateSocket()
			if err == nil || err.Error() != want {
				t.Fatalf("gate entry: got %v, want %q", err, want)
			}
			if _, err := unix.FcntlInt(gateSocketFD, unix.F_GETFD, 0); err == nil {
				t.Fatal("socket not closed on refusal")
			}
			return
		}
		m := supervisorMetadata{GateUID: 12345, GateGID: 12346, NodeUID: 12347, NodeGID: 12348, NodeHome: "/home/person"}
		if mode == "identity" {
			m.GateUID++
		}
		if err := installGateMetadata(gateMetadata{m, 1234}); err != nil {
			t.Fatal(err)
		}
		if mode == "ownership" {
			if err := unix.Fchown(gateSocketFD, 12345, 12346); err != nil {
				t.Fatal(err)
			}
		}
		groups := []int{}
		if mode == "groups" {
			groups = []int{12346}
		}
		if err := unix.Setgroups(groups); err != nil {
			t.Fatal(err)
		}
		if err := unix.Setresgid(12346, 12346, 12346); err != nil {
			t.Fatal(err)
		}
		if err := unix.Setresuid(12345, 12345, 12345); err != nil {
			t.Fatal(err)
		}
		if mode != "privileges" {
			if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
				t.Fatal(err)
			}
		}
		binary, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		if err := unix.Exec(binary, []string{binary, "-test.run=^TestGateRuntimeGuards$"}, []string{"TASKTO_GATE_GUARD_CHILD=verify", "TASKTO_GATE_GUARD_ERROR=" + os.Getenv("TASKTO_GATE_GUARD_ERROR")}); err != nil {
			t.Fatal(err)
		}
	}
	if os.Getenv("TASKTO_BOOTSTRAP_TEST") != "1" {
		t.Skip("requires a disposable privileged Linux container")
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		mode string
		want string
	}{
		{"identity", "gate identity verification failed"},
		{"groups", "gate identity verification failed"},
		{"privileges", "gate privilege verification failed"},
		{"ownership", "invalid gate socket ownership"},
		{"metadata", "untrusted gate metadata descriptor"},
		{"socket", "invalid gate socket ownership"},
	} {
		t.Run(test.mode, func(t *testing.T) {
			pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
			if err != nil {
				t.Fatal(err)
			}
			socket := os.NewFile(uintptr(pair[0]), "socket")
			peer := os.NewFile(uintptr(pair[1]), "peer")
			defer func() { _ = socket.Close(); _ = peer.Close() }()
			if test.mode == "socket" {
				_ = socket.Close()
				socket, err = os.Open("/dev/null")
				if err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command(binary, "-test.run=^TestGateRuntimeGuards$")
			mode := test.mode
			if mode == "metadata" {
				mode = "verify"
			}
			cmd.Env = []string{"TASKTO_GATE_GUARD_CHILD=" + mode, "TASKTO_GATE_GUARD_ERROR=" + test.want}
			cmd.ExtraFiles = []*os.File{socket, peer}
			out, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(out), "PASS") {
				t.Fatalf("%s: %s %v", mode, out, err)
			}
		})
	}
}
