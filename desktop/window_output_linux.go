package main

import (
	"os"

	"golang.org/x/sys/unix"
)

func takeOutput() (*os.File, error) {
	kept, err := unix.FcntlInt(uintptr(unix.Stdout), unix.F_DUPFD_CLOEXEC, 3)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(kept), "words"), unix.Dup3(unix.Stderr, unix.Stdout, 0)
}
