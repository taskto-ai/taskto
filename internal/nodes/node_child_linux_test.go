package nodes

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestAcceptNodeChild(t *testing.T) {
	for _, tc := range []struct {
		name        string
		invalid     string
		failProtect bool
	}{
		{name: "ready"}, {name: "protection fails", failProtect: true}, {name: "missing socket", invalid: "missing"}, {name: "pipe as socket", invalid: "socket"}, {name: "socket as writer", invalid: "writer"}, {name: "read end as writer", invalid: "reader"},
		{name: "credentials not enabled", invalid: "passcred"}, {name: "missing identity", invalid: "no identity"}, {name: "socket as identity", invalid: "identity socket"}, {name: "write end as identity", invalid: "identity writer"}, {name: "file as identity", invalid: "identity file"}, {name: "path only pipe as identity", invalid: "identity path"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer unix.Close(pair[0])
			if tc.invalid != "passcred" {
				if err := unix.SetsockoptInt(pair[1], unix.SOL_SOCKET, unix.SO_PASSCRED, 1); err != nil {
					t.Fatal(err)
				}
			}
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			ir, iw, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer iw.Close()
			socketFD, err := unix.Dup(pair[1])
			if err != nil {
				t.Fatal(err)
			}
			unix.Close(pair[1])
			writerFD, err := unix.Dup(int(w.Fd()))
			if err != nil {
				t.Fatal(err)
			}
			w.Close()
			identityFD, err := unix.Dup(int(ir.Fd()))
			if err != nil {
				t.Fatal(err)
			}
			ir.Close()
			switch tc.invalid {
			case "missing":
				unix.Close(socketFD)
			case "socket":
				unix.Close(socketFD)
				socketFD, err = unix.Dup(int(r.Fd()))
			case "writer":
				unix.Close(writerFD)
				writerFD, err = unix.Dup(pair[0])
			case "reader":
				unix.Close(writerFD)
				writerFD, err = unix.Dup(int(r.Fd()))
			case "no identity":
				unix.Close(identityFD)
			case "identity socket":
				unix.Close(identityFD)
				identityFD, err = unix.Dup(pair[0])
			case "identity file":
				unix.Close(identityFD)
				var file *os.File
				file, err = os.Open(os.DevNull)
				if err == nil {
					identityFD, err = unix.Dup(int(file.Fd()))
					file.Close()
				}
			case "identity path":
				unix.Close(identityFD)
				fifo := filepath.Join(t.TempDir(), "identity")
				if err = unix.Mkfifo(fifo, 0o600); err == nil {
					identityFD, err = unix.Open(fifo, unix.O_PATH, 0)
				}
			case "identity writer":
				unix.Close(identityFD)
				identityFD, err = unix.Dup(int(iw.Fd()))
			}
			if err != nil {
				t.Fatal(err)
			}
			called := false
			armed := false
			var handoff nodeChildHandoff
			socket, identity, err := handoff.accept(socketFD, writerFD, identityFD, func() error {
				called = true
				for _, fd := range []int{socketFD, writerFD, identityFD} {
					flags, e := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
					if e != nil || flags&unix.FD_CLOEXEC == 0 {
						t.Errorf("fd %d not protected: %v", fd, e)
					}
				}
				if tc.failProtect {
					return errors.New("refused")
				}
				return nil
			}, func() {
				armed = true
				raw, err := r.SyscallConn()
				if err != nil {
					t.Error(err)
					return
				}
				var n int
				var readErr error
				if err := raw.Read(func(fd uintptr) bool {
					n, readErr = unix.Read(int(fd), make([]byte, 1))
					return true
				}); err != nil {
					t.Error(err)
				}
				if !errors.Is(readErr, unix.EAGAIN) {
					t.Errorf("readiness was signalled before the node's deadline was set: %d, %v", n, readErr)
				}
			})
			if armed != (tc.invalid == "") {
				t.Fatalf("deadline set: %v, invalid: %q", armed, tc.invalid)
			}
			if tc.invalid == "" && !called {
				t.Fatal("protection not called")
			}
			if tc.invalid != "" && called {
				t.Fatal("protection called for invalid descriptors")
			}
			if tc.invalid == "" && !tc.failProtect {
				if err != nil {
					t.Fatal(err)
				}
				defer socket.Close()
				defer identity.Close()
				if int(identity.Fd()) != identityFD {
					t.Fatalf("identity descriptor %d, want %d", identity.Fd(), identityFD)
				}
				if again, againIdentity, err := handoff.accept(socketFD, writerFD, identityFD, func() error {
					t.Error("second call reached protection")
					return nil
				}, func() { t.Error("second call reached the deadline") }); err == nil || again != nil || againIdentity != nil {
					t.Fatal("second call accepted descriptor ownership")
				}
				for _, file := range []*os.File{socket, identity} {
					if _, err := unix.FcntlInt(file.Fd(), unix.F_GETFD, 0); err != nil {
						t.Fatalf("second call closed the first descriptors: %v", err)
					}
				}
				b, e := io.ReadAll(r)
				if e != nil || string(b) != readinessMarker {
					t.Fatalf("readiness %q: %v", b, e)
				}
			} else {
				if err == nil || socket != nil || identity != nil {
					t.Fatal("accepted invalid child")
				}
				for _, fd := range []int{socketFD, writerFD, identityFD} {
					if _, e := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); !errors.Is(e, unix.EBADF) {
						t.Fatalf("fd %d remains open: %v", fd, e)
					}
				}
				b, e := io.ReadAll(r)
				if e != nil || len(b) != 0 {
					t.Fatalf("unexpected readiness %q: %v", b, e)
				}
			}
		})
	}
}
