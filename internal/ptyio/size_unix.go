//go:build unix

package ptyio

import (
	"os"

	"golang.org/x/sys/unix"
)

func control(f *os.File, op func(int) error) error {
	raw, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var result error
	if err := raw.Control(func(fd uintptr) { result = op(int(fd)) }); err != nil {
		return err
	}
	return result
}

func Resize(tty *os.File, size Size) error {
	return control(tty, func(fd int) error {
		return unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &unix.Winsize{Col: size.Cols, Row: size.Rows})
	})
}

func SizeOf(tty *os.File) (Size, error) {
	var size Size
	err := control(tty, func(fd int) error {
		ws, err := unix.IoctlGetWinsize(fd, unix.TIOCGWINSZ)
		if err != nil {
			return err
		}
		size = Size{Cols: ws.Col, Rows: ws.Row}
		return nil
	})
	return size, err
}
