//go:build unix

package hostreport

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func readFile(dir, name string, owner uint32) ([]byte, error) {
	dirFD, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	fd, err := unix.Openat(dirFD, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	_ = unix.Close(dirFD)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), name)
	defer func() { _ = file.Close() }()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return nil, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return nil, errNotRegular
	}
	if st.Uid != owner {
		return nil, errOwner
	}
	if st.Size > MaxBytes {
		return nil, errTooLarge
	}
	return readLimited(file)
}

func refusedOpen(err error) bool {
	for _, refused := range []error{unix.ELOOP, unix.EMLINK, unix.ENXIO, unix.ENODEV, unix.EISDIR} {
		if errors.Is(err, refused) {
			return true
		}
	}
	return false
}
