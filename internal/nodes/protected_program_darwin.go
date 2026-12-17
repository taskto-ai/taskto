package nodes

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

var errSourceUnprotected = errors.New("the program being installed could be replaced by someone other than root while it is copied: run the installer from a location that only root can write, such as a root-owned directory like /usr/local/bin")

type fileIdentity struct {
	dev int32
	ino uint64
}

func identityOf(st *unix.Stat_t) fileIdentity {
	return fileIdentity{dev: st.Dev, ino: st.Ino}
}

var startupProgram = identifyRunningProgram()

func identifyRunningProgram() *fileIdentity {
	path, err := os.Executable()
	if err != nil {
		return nil
	}
	var st unix.Stat_t
	if unix.Stat(path, &st) != nil {
		return nil
	}
	identity := identityOf(&st)
	return &identity
}

type sourceProtection struct {
	owner         func(uid uint32) bool
	pathACL       func(path string) (bool, error)
	descriptorACL func(fd int) (bool, error)
	top           string
	startup       *fileIdentity
}

func productionSourceProtection() sourceProtection {
	return sourceProtection{
		owner:         func(uid uint32) bool { return uid == 0 },
		pathACL:       pathWritableByACL,
		descriptorACL: descriptorWritableByACL,
		top:           "/",
		startup:       startupProgram,
	}
}

func (p sourceProtection) closedToOthers(st *unix.Stat_t) bool {
	return p.owner(st.Uid) && st.Mode&(unix.S_IWGRP|unix.S_IWOTH) == 0
}

func (p sourceProtection) checkAncestors(path string) error {
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		var st unix.Stat_t
		if err := unix.Lstat(dir, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || !p.closedToOthers(&st) {
			return errSourceUnprotected
		}
		if writable, err := p.pathACL(dir); err != nil || writable {
			return errSourceUnprotected
		}
		if dir == p.top || dir == filepath.Dir(dir) {
			return nil
		}
	}
}

func (p sourceProtection) open(path string) (*os.File, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(resolved) {
		return nil, errSourceUnprotected
	}
	if err = p.checkAncestors(resolved); err != nil {
		return nil, err
	}
	fd, err := unix.Open(resolved, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), resolved)
	if err = p.checkOpened(fd, resolved); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

func (p sourceProtection) checkOpened(fd int, path string) error {
	var opened, named unix.Stat_t
	if unix.Fstat(fd, &opened) != nil || unix.Lstat(path, &named) != nil {
		return errSourceUnprotected
	}
	if opened.Mode&unix.S_IFMT != unix.S_IFREG || !p.closedToOthers(&opened) || identityOf(&opened) != identityOf(&named) {
		return errSourceUnprotected
	}
	if p.startup != nil && identityOf(&opened) != *p.startup {
		return errSourceUnprotected
	}
	if writable, err := p.descriptorACL(fd); err != nil || writable {
		return errSourceUnprotected
	}
	return nil
}

func openProtectedRunningProgram() (*os.File, error) {
	path, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return productionSourceProtection().open(path)
}
