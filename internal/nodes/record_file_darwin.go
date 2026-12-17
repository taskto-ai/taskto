package nodes

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

func openRecordDirectory(path string) (int, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return -1, errors.New("invalid metadata directory")
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	for _, part := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		if err = requireRecordDirectory(fd); err != nil {
			_ = unix.Close(fd)
			return -1, err
		}
		next, openErr := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		_ = unix.Close(fd)
		if openErr != nil {
			return -1, openErr
		}
		fd = next
	}
	if err = requireRecordDirectory(fd); err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

func requireRecordDirectory(fd int) error {
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Uid != 0 || st.Mode&0022 != 0 {
		return errors.New("untrusted metadata directory")
	}
	return nil
}

func replaceRecordFileAt(path string, data []byte) error {
	dir, err := openRecordDirectory(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(dir) }()
	var random [16]byte
	if _, err = rand.Read(random[:]); err != nil {
		return err
	}
	temp := ".replace-" + hex.EncodeToString(random[:])
	fd, err := unix.Openat(dir, temp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), "replacement")
	_, err = file.Write(data)
	if err == nil {
		err = fullSync(fd)
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = unix.Renameat(dir, temp, dir, filepath.Base(path))
	}
	if err != nil {
		_ = unix.Unlinkat(dir, temp, 0)
		return err
	}
	return fullSync(dir)
}

type stateLock struct{ file *os.File }

func (l *stateLock) release() { _ = l.file.Close() }

func lockStateDirectory(path string) (*stateLock, error) {
	dir, err := openRecordDirectory(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = unix.Close(dir) }()
	return lockStateFileIn(dir, 0)
}

func lockStateFileIn(dir int, owner uint32) (*stateLock, error) {
	fd, err := unix.Openat(dir, stateLockName, unix.O_RDWR|unix.O_CREAT|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), stateLockName)
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Uid != owner || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&0777 != 0600 || st.Nlink != 1 {
		_ = file.Close()
		return nil, errors.New("untrusted install lock")
	}
	if err = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = file.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, errInstallBusy
		}
		return nil, err
	}
	return &stateLock{file: file}, nil
}

func removeRecordFileAt(path string) error {
	dir, err := openRecordDirectory(filepath.Dir(path))
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(dir) }()
	if err = unix.Unlinkat(dir, filepath.Base(path), 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return err
	}
	return fullSync(dir)
}
