package nodes

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	nodeCopyDir  = "/usr/local/libexec/taskto"
	nodeUnitDir  = "/etc/systemd/system"
	nodeUnitName = "taskto-node.service"
)

var errUntrustedInstallPath = errors.New("an installed path is not root's, or is writable by others, or is a link")

func checkRootDirectory(st *unix.Stat_t) error {
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != 0 || st.Mode&0022 != 0 {
		return errUntrustedInstallPath
	}
	return nil
}

func ensureRootDirectory(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return errUntrustedInstallPath
	}
	var root unix.Stat_t
	if err := unix.Lstat("/", &root); err != nil || checkRootDirectory(&root) != nil {
		return errUntrustedInstallPath
	}
	current := ""
	for _, part := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		parent := current + "/"
		current += "/" + part
		var st unix.Stat_t
		err := unix.Lstat(current, &st)
		if errors.Is(err, unix.ENOENT) {
			if err = unix.Mkdir(current, 0755); err != nil {
				return err
			}
			if err = unix.Chmod(current, 0755); err != nil {
				return err
			}
			if err = syncDirectoryPath(parent); err != nil {
				return err
			}
			err = unix.Lstat(current, &st)
		}
		if err != nil {
			return err
		}
		if err := checkRootDirectory(&st); err != nil {
			return err
		}
	}
	return syncDirectoryPath(path)
}

var syncDirectoryPath = func(path string) error {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	err = unix.Fsync(fd)
	return errors.Join(err, unix.Close(fd))
}

func installRootFile(dir, name string, mode uint32, src io.Reader) (err error) {
	dirFD, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unix.Close(dirFD)) }()
	var st unix.Stat_t
	if err = unix.Fstat(dirFD, &st); err != nil {
		return err
	}
	if err = checkRootDirectory(&st); err != nil {
		return err
	}
	var random [8]byte
	if _, err = rand.Read(random[:]); err != nil {
		return err
	}
	temp := ".install-" + hex.EncodeToString(random[:])
	fd, err := unix.Openat(dirFD, temp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	kept := false
	defer func() {
		if !kept {
			_ = unix.Unlinkat(dirFD, temp, 0)
		}
	}()
	err = unix.Fchown(fd, 0, 0)
	if err == nil {
		err = unix.Fchmod(fd, mode)
	}
	if err == nil {
		err = copyToDescriptor(fd, src)
	}
	if err == nil {
		err = unix.Fsync(fd)
	}
	if closeErr := unix.Close(fd); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = unix.Renameat(dirFD, temp, dirFD, name); err != nil {
		return fmt.Errorf("install %s: %w", name, err)
	}
	kept = true
	return unix.Fsync(dirFD)
}

func copyToDescriptor(fd int, src io.Reader) error {
	buf := make([]byte, 1<<16)
	for {
		n, err := src.Read(buf)
		for written := 0; written < n; {
			w, werr := unix.Write(fd, buf[written:n])
			if werr != nil {
				return werr
			}
			written += w
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func removeRootFile(dir, name string) (bool, error) {
	dirFD, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = unix.Close(dirFD) }()
	err = unix.Unlinkat(dirFD, name, 0)
	if err != nil && !errors.Is(err, unix.ENOENT) {
		return false, err
	}
	return err == nil, syncDirectoryPath(dir)
}

func removeTree(path string) error {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); errors.Is(err, unix.ENOENT) {
		return syncDirectoryPath(filepath.Dir(path))
	} else if err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return errUntrustedInstallPath
	}
	if err := os.RemoveAll(path); err != nil {
		return err
	}
	return syncDirectoryPath(filepath.Dir(path))
}
