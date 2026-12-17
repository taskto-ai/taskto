//go:build unix

package cliworker

import (
	"os"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

const fdSweepLimit = 1 << 16

func closeInheritedOnExec() {
	for _, dir := range []string{"/proc/self/fd", "/dev/fd"} {
		if markListedOnExec(dir) {
			return
		}
	}
	limit := uint64(fdSweepLimit)
	var rl syscall.Rlimit
	if syscall.Getrlimit(syscall.RLIMIT_NOFILE, &rl) == nil && rl.Cur < limit {
		limit = rl.Cur
	}
	for fd := 3; uint64(fd) < limit; fd++ {
		unix.CloseOnExec(fd)
	}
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
