//go:build unix

package cliworker

import (
	"errors"
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

func TestTheHelperRefusesToStartWhenItCannotListItsDescriptors(t *testing.T) {
	missing := t.TempDir() + "/none"
	if err := closeListedOnExec([]string{missing}); !errors.Is(err, errDescriptorSweep) {
		t.Fatalf("closeListedOnExec without a listing = %v, want errDescriptorSweep", err)
	}
	if err := closeListedOnExec([]string{missing, "/dev/fd"}); err != nil {
		t.Fatalf("closeListedOnExec with /dev/fd = %v", err)
	}
}

func TestADescriptorAboveALoweredSoftLimitIsStillClosedOnExec(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	high, err := unix.FcntlInt(r.Fd(), unix.F_DUPFD, 200)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(high)
	if _, err := unix.FcntlInt(uintptr(high), unix.F_SETFD, 0); err != nil {
		t.Fatal(err)
	}
	var saved unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_NOFILE, &saved); err != nil {
		t.Fatal(err)
	}
	lowered := saved
	lowered.Cur = 64
	if err := unix.Setrlimit(unix.RLIMIT_NOFILE, &lowered); err != nil {
		t.Fatal(err)
	}
	sweepErr := closeInheritedOnExec()
	if err := unix.Setrlimit(unix.RLIMIT_NOFILE, &saved); err != nil {
		t.Fatal(err)
	}
	if sweepErr != nil {
		t.Fatalf("closeInheritedOnExec = %v", sweepErr)
	}
	flags, err := unix.FcntlInt(uintptr(high), unix.F_GETFD, 0)
	if err != nil {
		t.Fatal(err)
	}
	if flags&unix.FD_CLOEXEC == 0 {
		t.Fatalf("descriptor %d above the soft limit of 64 was left open across exec", high)
	}
}
