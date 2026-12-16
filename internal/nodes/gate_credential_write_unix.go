//go:build linux || darwin

package nodes

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

const gatePairLockName = ".pair.lock"

var (
	syncDirectory = unix.Fsync
	syncFile      = func(f *os.File) error { return f.Sync() }
	chmodLock     = unix.Fchmod

	unlinkCredential = func(dir int) error { return unix.Unlinkat(dir, gateCredentialName, 0) }
)

type gateCredentials struct{ state *os.File }

func (g gateCredentials) exists() (bool, error) {
	var st unix.Stat_t
	err := unix.Fstatat(int(g.state.Fd()), gateCredentialName, &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return true, errGateCredentialUnusable
	}
	return true, nil
}

func (g gateCredentials) openLock() (int, error) {
	return unix.Openat(int(g.state.Fd()), gatePairLockName, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
}

func (g gateCredentials) createLock() error {
	dir := int(g.state.Fd())
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return err
	}
	temp := ".lock-" + hex.EncodeToString(random[:])
	fd, err := unix.Openat(dir, temp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Unlinkat(dir, temp, 0) }()
	err = chmodLock(fd, 0600)
	if closeErr := unix.Close(fd); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := unix.Linkat(dir, temp, dir, gatePairLockName, 0); err != nil && !errors.Is(err, unix.EEXIST) {
		return err
	}
	return nil
}

func (g gateCredentials) lock() (func(), error) {
	fd, err := g.openLock()
	if errors.Is(err, unix.ENOENT) {
		if err = g.createLock(); err == nil {
			fd, err = g.openLock()
		}
	}
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = unix.Close(fd)
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, errGatePairBusy
		}
		return nil, err
	}
	return func() { _ = unix.Close(fd) }, nil
}

func (g gateCredentials) write(credential string) error {
	dir := int(g.state.Fd())
	syncFD, err := unix.Openat(dir, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(syncFD) }()
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return err
	}
	temp := ".credential-" + hex.EncodeToString(random[:])
	fd, err := unix.Openat(dir, temp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Unlinkat(dir, temp, 0) }()
	file := os.NewFile(uintptr(fd), "gate credential temporary file")
	err = file.Chmod(0600)
	if err == nil {
		_, err = file.WriteString(credential)
	}
	if err == nil {
		err = syncFile(file)
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := renameNoReplace(dir, temp, gateCredentialName); err != nil {
		if errors.Is(err, unix.EEXIST) {
			return errGateCredentialExists
		}
		return err
	}
	if err := syncDirectory(syncFD); err != nil {
		return errors.Join(err, g.retract(syncFD))
	}
	return nil
}

func (g gateCredentials) syncEntries() error {
	fd, err := unix.Openat(int(g.state.Fd()), ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	return syncDirectory(fd)
}

func (g gateCredentials) retract(syncFD int) error {
	if err := unlinkCredential(int(g.state.Fd())); err != nil && !errors.Is(err, unix.ENOENT) {
		return err
	}
	return syncDirectory(syncFD)
}
