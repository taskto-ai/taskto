//go:build linux

package cliworker

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

var errUntrustedProgram = errors.New("the CLI program is not one this computer trusts")

var trustedUID = os.Geteuid

type heldProgram struct {
	path string
	file *os.File
}

func trustedInfo(st *unix.Stat_t, wantDir bool) bool {
	kind := st.Mode & unix.S_IFMT
	if wantDir {
		if kind != unix.S_IFDIR {
			return false
		}
	} else if kind != unix.S_IFREG || st.Mode&0o111 == 0 {
		return false
	}
	owner := int(st.Uid)
	return (owner == 0 || owner == trustedUID()) && st.Mode&0o022 == 0
}

func openHeldProgram(path string) (*heldProgram, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errUntrustedProgram
	}
	dir, err := unix.Open(filepath.Dir(path), unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errUntrustedProgram, err)
	}
	defer unix.Close(dir)
	var st unix.Stat_t
	if err := unix.Fstat(dir, &st); err != nil || !trustedInfo(&st, true) {
		return nil, errUntrustedProgram
	}
	fd, err := unix.Openat(dir, filepath.Base(path), unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errUntrustedProgram, err)
	}
	file := os.NewFile(uintptr(fd), path)
	if err := unix.Fstat(fd, &st); err != nil || !trustedInfo(&st, false) {
		file.Close()
		return nil, errUntrustedProgram
	}
	return &heldProgram{path: path, file: file}, nil
}

func (p *heldProgram) close() { p.file.Close() }

func (p *heldProgram) descriptorPath() string {
	return "/proc/self/fd/" + strconv.Itoa(int(p.file.Fd()))
}

func (p *heldProgram) isScript() (bool, error) {
	f, err := os.OpenFile(p.descriptorPath(), os.O_RDONLY|syscall.O_CLOEXEC, 0)
	if errors.Is(err, os.ErrPermission) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	var head [2]byte
	if _, err := io.ReadFull(f, head[:]); err != nil {
		return false, err
	}
	return head == [2]byte{'#', '!'}, nil
}

func (p *heldProgram) target() (string, error) {
	script, err := p.isScript()
	if err != nil {
		return "", fmt.Errorf("%w: %w", errUntrustedProgram, err)
	}
	if !script {
		return p.descriptorPath(), nil
	}
	held, err := p.file.Stat()
	if err != nil {
		return "", err
	}
	now, err := os.Stat(p.path)
	if err != nil || !os.SameFile(held, now) {
		return "", errUntrustedProgram
	}
	return p.path, nil
}

func (p *heldProgram) exec(argv, env []string) error {
	target, err := p.target()
	if err != nil {
		return err
	}
	return syscall.Exec(target, argv, env)
}
