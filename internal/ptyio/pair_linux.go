package ptyio

import (
	"os"

	"golang.org/x/sys/unix"
)

func openPeer(master *os.File) (*os.File, error) {
	var peer *os.File
	err := control(master, func(fd int) error {
		if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
			return err
		}
		slave, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), unix.TIOCGPTPEER, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC)
		if errno != 0 {
			return errno
		}
		peer = os.NewFile(slave, "terminal")
		return nil
	})
	return peer, err
}
