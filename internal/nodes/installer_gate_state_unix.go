//go:build linux || darwin

package nodes

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

func ProvisionInstallerGateState() error {
	return provisionInstallerGateStateAt(supervisorMetadataPath, GateStatePath)
}

func provisionInstallerGateStateAt(metadataPath, path string) error {
	if unix.Getuid() != 0 || unix.Geteuid() != 0 {
		return errors.New("installer requires root")
	}
	metadata, err := readSupervisorMetadataAt(metadataPath)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return errors.New("invalid gate state path")
	}
	if err := prepareInstallerMetadataDirectoriesAt(filepath.Dir(path)); err != nil {
		return err
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	for _, part := range parts[:len(parts)-1] {
		var st unix.Stat_t
		if unix.Fstat(fd, &st) != nil || st.Uid != 0 || st.Mode&0022 != 0 {
			return errGateState
		}
		next, e := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if e != nil {
			return e
		}
		_ = unix.Close(fd)
		fd = next
	}
	var parent unix.Stat_t
	if unix.Fstat(fd, &parent) != nil || parent.Uid != 0 || parent.Mode&0022 != 0 {
		return errGateState
	}
	if err := unix.Flock(fd, unix.LOCK_EX); err != nil {
		return err
	}
	name := parts[len(parts)-1]
	if err = unix.Mkdirat(fd, name, 0700); err != nil && !errors.Is(err, unix.EEXIST) {
		return err
	}
	child, err := unix.Openat(fd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(child), "gate state")
	defer func() { _ = file.Close() }()
	var st unix.Stat_t
	if unix.Fstat(child, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return errGateState
	}
	if st.Uid != metadata.GateUID || st.Gid != metadata.GateGID || st.Mode&07777 != 0700 {
		if st.Uid != 0 || st.Mode&^(unix.S_IFMT|unix.S_ISGID|0700) != 0 {
			return errGateState
		}
		_, err = file.Readdirnames(1)
		if !errors.Is(err, io.EOF) {
			return errGateState
		}
		if err = unix.Fchmod(child, 0700); err != nil {
			return err
		}
		if err = unix.Fchown(child, int(metadata.GateUID), int(metadata.GateGID)); err != nil {
			return err
		}
	}
	if err = file.Sync(); err != nil {
		return err
	}
	return unix.Fsync(fd)
}
