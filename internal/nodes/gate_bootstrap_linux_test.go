package nodes

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestGateBootstrapInvalidInputs(t *testing.T) {
	for _, tc := range []struct {
		ids  [4]uint32
		home string
	}{
		{[4]uint32{0, 2, 3, 4}, "/tmp"}, {[4]uint32{1, 0, 3, 4}, "/tmp"},
		{[4]uint32{1, 2, 0, 4}, "/tmp"}, {[4]uint32{1, 2, 3, 0}, "/tmp"},
		{[4]uint32{^uint32(0), 2, 3, 4}, "/tmp"}, {[4]uint32{1, ^uint32(0), 3, 4}, "/tmp"},
		{[4]uint32{1, 2, ^uint32(0), 4}, "/tmp"}, {[4]uint32{1, 2, 3, ^uint32(0)}, "/tmp"},
		{[4]uint32{1, 2, 1, 4}, "/tmp"}, {[4]uint32{1, 2, 3, 2}, "/tmp"},
		{[4]uint32{1, 2, 3, 4}, "/"}, {[4]uint32{1, 2, 3, 4}, "relative"}, {[4]uint32{1, 2, 3, 4}, "/tmp/../tmp"},
	} {
		if err := bootstrapGate(tc.ids[0], tc.ids[1], tc.ids[2], tc.ids[3], tc.home); err == nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
}

func TestGateBootstrapChild(t *testing.T) {
	if os.Getenv("TASKTO_BOOTSTRAP_CHILD") != "1" {
		return
	}
	err := bootstrapGateWith(12345, 12346, 12347, 12348, os.Getenv("TASKTO_BOOTSTRAP_HOME"), func() error {
		fd := uintptr(gateSocketFD + 1)
		flags, err := unix.FcntlInt(fd, unix.F_GETFD, 0)
		if err != nil {
			return fmt.Errorf("fixture descriptor was not kept open until exec: %w", err)
		}
		if flags&unix.FD_CLOEXEC == 0 {
			return fmt.Errorf("fixture descriptor not marked close-on-exec: flags %d", flags)
		}
		fixture := os.Getenv("TASKTO_BOOTSTRAP_FIXTURE")
		return unix.Exec(fixture, []string{fixture}, []string{"PATH=/usr/bin:/bin", "LANG=C"})
	})
	t.Fatalf("bootstrap failed: %v", err)
}

func TestGateBootstrapFixture(t *testing.T) {
	if os.Getenv("TASKTO_BOOTSTRAP_TEST") != "1" {
		t.Skip("requires a disposable privileged Linux container")
	}
	dir, err := os.MkdirTemp("/", "taskto-gate-bootstrap-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	fixture := filepath.Join(dir, "gate")
	if err := os.WriteFile(fixture, []byte("#!/bin/sh\nid -u; id -g; id -G; test ! -e /proc/self/fd/4 || exit 2; test ! -e \"$(dirname \"$0\")/home/marker\" || exit 3; echo gate-ran\n"), 0755); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(dir, "home")
	if err := os.Mkdir(home, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(home, 12347, 12348); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "marker"), []byte("private"), 0644); err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		home    string
		success bool
	}{{home, true}, {home + "/missing", false}} {
		pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		socket := os.NewFile(uintptr(pair[0]), "gate")
		peer := os.NewFile(uintptr(pair[1]), "peer")
		extra, err := os.Open("/dev/null")
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(binary, "-test.run=^TestGateBootstrapChild$")
		cmd.Env = append(os.Environ(), "TASKTO_BOOTSTRAP_CHILD=1", "TASKTO_BOOTSTRAP_HOME="+test.home, "TASKTO_BOOTSTRAP_FIXTURE="+fixture)
		cmd.ExtraFiles = []*os.File{socket, extra}
		output, err := cmd.CombinedOutput()
		_ = socket.Close()
		_ = peer.Close()
		_ = extra.Close()
		if test.success {
			if err != nil || string(output) != "12345\n12346\n12346\ngate-ran\n" {
				t.Fatalf("successful bootstrap: %s %v", output, err)
			}
		} else if err == nil || strings.Contains(string(output), "gate-ran") || !strings.Contains(string(output), "invalid gate bootstrap home") {
			t.Fatalf("failed bootstrap: %s %v", output, err)
		}
	}
}

func TestGateHomeSelection(t *testing.T) {
	if os.Getenv("TASKTO_BOOTSTRAP_TEST") != "1" {
		t.Skip("requires a disposable privileged Linux container")
	}
	dir, err := os.MkdirTemp("/", "taskto-gate-home-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	home := filepath.Join(dir, "home")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	fd, err := openGateHome(home, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Close(fd) }()
	if err := checkGateHome(home, fd); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(home, home+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	if err := checkGateHome(home, fd); err == nil {
		t.Fatal("accepted replaced home")
	}
	if err := os.Symlink(home, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if linkFD, err := openGateHome(filepath.Join(dir, "link"), 0); err == nil {
		_ = unix.Close(linkFD)
		t.Fatal("accepted symlink")
	}
	if err := os.Chmod(dir, 0777); err != nil {
		t.Fatal(err)
	}
	if unsafeFD, err := openGateHome(home, 0); err == nil {
		_ = unix.Close(unsafeFD)
		t.Fatal("accepted writable ancestor")
	}
}
