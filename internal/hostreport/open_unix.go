//go:build unix

package hostreport

import (
	"os"

	"golang.org/x/sys/unix"
)

const (
	directoryFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NONBLOCK | unix.O_CLOEXEC
	entryFlags     = unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC
)

func readFile(dir, name string, owner uint32) ([]byte, error) {
	dirFD, err := openDirectory(dir)
	if err != nil {
		return nil, err
	}
	fd, err := openEntry(dirFD, name)
	_ = unix.Close(dirFD)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), name)
	defer func() { _ = file.Close() }()
	if err := inspect(fd, owner); err != nil {
		return nil, err
	}
	return readLimited(file)
}

func openDirectory(dir string) (int, error) {
	return unix.Open(dir, directoryFlags, 0)
}

func openEntry(dirFD int, name string) (int, error) {
	fd, err := unix.Openat(dirFD, name, entryFlags, 0)
	if err == nil {
		return fd, nil
	}
	var st unix.Stat_t
	if unix.Fstatat(dirFD, name, &st, unix.AT_SYMLINK_NOFOLLOW) == nil && st.Mode&unix.S_IFMT != unix.S_IFREG {
		return -1, errNotRegular
	}
	return -1, err
}

func inspect(fd int, owner uint32) error {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return errNotRegular
	}
	if st.Uid != owner {
		return errOwner
	}
	if st.Size > MaxBytes {
		return errTooLarge
	}
	return nil
}
