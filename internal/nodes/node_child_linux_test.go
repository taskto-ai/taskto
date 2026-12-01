package nodes

import (
	"errors"
	"io"
	"os"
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
	} {
		t.Run(tc.name, func(t *testing.T) {
			pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer unix.Close(pair[0])
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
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
			}
			if err != nil {
				t.Fatal(err)
			}
			called := false
			var handoff nodeChildHandoff
			socket, err := handoff.accept(socketFD, writerFD, func() error {
				called = true
				for _, fd := range []int{socketFD, writerFD} {
					flags, e := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
					if e != nil || flags&unix.FD_CLOEXEC == 0 {
						t.Errorf("fd %d not protected: %v", fd, e)
					}
				}
				if tc.failProtect {
					return errors.New("refused")
				}
				return nil
			})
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
				if again, err := handoff.accept(socketFD, writerFD, func() error {
					t.Error("second call reached protection")
					return nil
				}); err == nil || again != nil {
					t.Fatal("second call accepted descriptor ownership")
				}
				if _, err := unix.FcntlInt(socket.Fd(), unix.F_GETFD, 0); err != nil {
					t.Fatalf("second call closed the first socket: %v", err)
				}
				b, e := io.ReadAll(r)
				if e != nil || string(b) != readinessMarker {
					t.Fatalf("readiness %q: %v", b, e)
				}
			} else {
				if err == nil || socket != nil {
					t.Fatal("accepted invalid child")
				}
				for _, fd := range []int{socketFD, writerFD} {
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
