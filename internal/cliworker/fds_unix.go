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
	limit := fdSweepLimit
	var rl syscall.Rlimit
	if syscall.Getrlimit(syscall.RLIMIT_NOFILE, &rl) == nil && rl.Cur < uint64(limit) {
		limit = int(rl.Cur)
	}
	for fd := 3; fd < limit; fd++ {
		unix.CloseOnExec(fd)
	}
}

func markListedOnExec(dir string) bool {
	d, err := os.Open(dir)
	if err != nil {
		return false
	}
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
