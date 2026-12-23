//go:build unix

package ptyio

import (
	"errors"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

var ErrDescriptorSweep = errors.New("the inherited descriptors can't be listed")

func CloseInheritedOnExec() error {
	return CloseListedOnExec([]string{"/proc/self/fd", "/dev/fd"})
}

func CloseListedOnExec(dirs []string) error {
	for _, dir := range dirs {
		if markListedOnExec(dir) {
			return nil
		}
	}
	return ErrDescriptorSweep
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
