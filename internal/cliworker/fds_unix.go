//go:build unix

package cliworker

import (
	"errors"
	"os"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

const fdSweepLimit = 1 << 20

var errDescriptorSweep = errors.New("the inherited descriptors can't all be closed")

func closeInheritedOnExec() error {
	for _, dir := range []string{"/proc/self/fd", "/dev/fd"} {
		if markListedOnExec(dir) {
			return nil
		}
	}
	var rl syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &rl); err != nil {
		return errDescriptorSweep
	}
	return sweepUpTo(rl.Cur)
}

func sweepUpTo(limit uint64) error {
	if limit > fdSweepLimit {
		return errDescriptorSweep
	}
	for fd := 3; uint64(fd) < limit; fd++ {
		unix.CloseOnExec(fd)
	}
	return nil
}

func markListedOnExec(dir string) bool {
	raw, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	d := os.NewFile(uintptr(raw), dir)
	names, err := d.Readdirnames(-1)
	d.Close()
	if err != nil {
		return false
	}
	for _, name := range names {
		fd, err := strconv.Atoi(name)
		if err != nil || fd < 3 {
			continue
		}
		unix.CloseOnExec(fd)
	}
	return true
}
