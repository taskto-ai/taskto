//go:build linux || darwin

package nodes

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

func installerMetadataBytes(selected supervisorMetadata) ([]byte, error) {
	if unix.Getuid() != 0 || unix.Geteuid() != 0 {
		return nil, errors.New("provisioning requires root")
	}
	data, err := json.Marshal(selected)
	if err != nil {
		return nil, err
	}
	if len(data) > supervisorMetadataLimit {
		return nil, errors.New("metadata too large")
	}
	decoded, err := decodeSupervisorMetadata(data)
	if err != nil {
		return nil, err
	}
	if decoded != selected {
		return nil, errors.New("metadata cannot be encoded without loss")
	}
	home, err := openGateHome(selected.NodeHome, selected.NodeUID)
	if err != nil {
		return nil, err
	}
	_ = unix.Close(home)
	return data, nil
}

func provisionSupervisorMetadataAt(path string, selected supervisorMetadata) error {
	data, err := installerMetadataBytes(selected)
	if err != nil {
		return err
	}
	return provisionRootFileAt(path, data, func(existing []byte) error {
		decoded, err := decodeSupervisorMetadata(existing)
		if err != nil || decoded != selected {
			return errors.New("existing metadata differs or is invalid")
		}
		return nil
	})
}

func provisionRootFileAt(path string, data []byte, same func([]byte) error) error {
	var err error
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return errors.New("invalid metadata path")
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	for _, part := range parts[:len(parts)-1] {
		var st unix.Stat_t
		if err = unix.Fstat(fd, &st); err != nil || st.Uid != 0 || st.Mode&0022 != 0 {
			return errors.New("untrusted metadata directory")
		}
		next, e := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if e != nil {
			return e
		}
		_ = unix.Close(fd)
		fd = next
	}
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err != nil || st.Uid != 0 || st.Mode&0022 != 0 {
		return errors.New("untrusted metadata directory")
	}
	name := parts[len(parts)-1]
	checkExisting := func() error {
		f, e := unix.Openat(fd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if e != nil {
			return e
		}
		file := os.NewFile(uintptr(f), "metadata")
		defer func() { _ = file.Close() }()
		var s unix.Stat_t
		if e = unix.Fstat(f, &s); e != nil || s.Mode&unix.S_IFMT != unix.S_IFREG || s.Uid != 0 || s.Mode&0022 != 0 {
			return errors.New("untrusted existing metadata")
		}
		b, e := io.ReadAll(io.LimitReader(file, supervisorMetadataLimit+1))
		if e != nil || len(b) > supervisorMetadataLimit {
			return errors.New("invalid existing metadata")
		}
		return same(b)
	}
	if err = checkExisting(); err == nil {
		return unix.Fsync(fd)
	} else if !errors.Is(err, unix.ENOENT) {
		return err
	}
	var random [16]byte
	if _, err = rand.Read(random[:]); err != nil {
		return err
	}
	temp := ".supervisor-" + hex.EncodeToString(random[:])
	f, err := unix.Openat(fd, temp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Unlinkat(fd, temp, 0) }()
	file := os.NewFile(uintptr(f), "metadata temporary file")
	if err = file.Chmod(0600); err == nil {
		_, err = file.Write(data)
	}
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = unix.Linkat(fd, temp, fd, name, 0); errors.Is(err, unix.EEXIST) {
		if err = checkExisting(); err != nil {
			return err
		}
	} else if err != nil {
		return fmt.Errorf("install metadata: %w", err)
	}
	if err = unix.Unlinkat(fd, temp, 0); err != nil {
		return err
	}
	return unix.Fsync(fd)
}
