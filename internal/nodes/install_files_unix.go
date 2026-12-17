//go:build linux || darwin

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

var (
	installOwnerUID uint32
	installOwnerGID uint32
)

const installStagingPrefix = ".taskto-staging-"

func newStagingName() (string, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	return installStagingPrefix + hex.EncodeToString(random[:]), nil
}

var errUntrustedInstallPath = errors.New("an installed path is not root's, or is writable by others, or is a link")

func checkRootDirectory(st *unix.Stat_t) error {
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != installOwnerUID || st.Mode&0022 != 0 {
		return errUntrustedInstallPath
	}
	return nil
}

func ensureRootDirectory(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return errUntrustedInstallPath
	}
	path = canonicalInstallPath(path)
	var root unix.Stat_t
	if err := unix.Lstat("/", &root); err != nil || checkRootDirectory(&root) != nil || checkPathACL("/") != nil {
		return errUntrustedInstallPath
	}
	current := ""
	for _, part := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		current += "/" + part
		var st unix.Stat_t
		err := unix.Lstat(current, &st)
		if errors.Is(err, unix.ENOENT) {
			if err = makeRootDirectory(current); err != nil {
				return err
			}
			if err = unix.Chmod(current, 0755); err != nil {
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
		if err := checkPathACL(current); err != nil {
			return err
		}
		if err := syncDirectoryPath(filepath.Dir(current)); err != nil {
			return err
		}
	}
	return syncDirectoryPath(path)
}

func makeRootDirectory(path string) error {
	old := unix.Umask(0)
	defer unix.Umask(old)
	return unix.Mkdir(path, 0755)
}

func openDirectoryNoLinks(path string) (int, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return -1, errUntrustedInstallPath
	}
	path = canonicalInstallPath(path)
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	for _, part := range strings.Split(strings.Trim(path, "/"), "/") {
		if err != nil || part == "" {
			break
		}
		var next int
		next, err = unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		_ = unix.Close(fd)
		fd = next
	}
	return fd, err
}

func openRootDirectory(path string) (int, error) {
	fd, err := openDirectoryNoLinks(path)
	if err != nil {
		return -1, err
	}
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err == nil {
		err = checkRootDirectory(&st)
	}
	if err == nil {
		err = checkDescriptorACL(fd)
	}
	if err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

var fsyncFile = fullSync

var syncDirectoryPath = func(path string) error {
	fd, err := openDirectoryNoLinks(path)
	if err != nil {
		return err
	}
	err = fullSync(fd)
	return errors.Join(err, unix.Close(fd))
}

func installRootFile(dir, name string, mode uint32, src io.Reader) error {
	return installRootFileWith(dir, name, mode, src, true)
}

func installRootFileWith(dir, name string, mode uint32, src io.Reader, replace bool) (err error) {
	dirFD, err := openRootDirectory(dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unix.Close(dirFD)) }()
	temp, err := newStagingName()
	if err != nil {
		return err
	}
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
	file := os.NewFile(uintptr(fd), temp)
	err = unix.Fchown(fd, int(installOwnerUID), int(installOwnerGID))
	if err == nil {
		err = unix.Fchmod(fd, mode)
	}
	if err == nil {
		_, err = io.Copy(file, src)
	}
	if err == nil {
		err = fsyncFile(fd)
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = publishRootFile(dirFD, temp, name, replace); err != nil {
		return fmt.Errorf("install %s: %w", name, err)
	}
	kept = true
	return fsyncFile(dirFD)
}

func publishRootFile(dirFD int, from, to string, replace bool) error {
	if replace {
		return unix.Renameat(dirFD, from, dirFD, to)
	}
	return renameNoReplace(dirFD, from, to)
}

func removeRootFile(dir, name string) (bool, error) {
	dirFD, err := openDirectoryNoLinks(dir)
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
	parent := filepath.Dir(path)
	parentFD, err := openDirectoryNoLinks(parent)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(parentFD) }()
	var st unix.Stat_t
	switch err = unix.Fstatat(parentFD, filepath.Base(path), &st, unix.AT_SYMLINK_NOFOLLOW); {
	case err == nil && st.Mode&unix.S_IFMT != unix.S_IFDIR:
		return errUntrustedInstallPath
	case err == nil:
		if err = removeDirectoryEntry(parentFD, filepath.Base(path)); err != nil {
			return err
		}
		if unix.Fstatat(parentFD, filepath.Base(path), &st, unix.AT_SYMLINK_NOFOLLOW) == nil {
			return errors.New("the directory is still there after its removal")
		}
	case !errors.Is(err, unix.ENOENT):
		return err
	}
	return syncDirectoryPath(parent)
}
