package nodes

import (
	"errors"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

const gateMarker = "/var/lib/taskto/node-gate-made"

const gateMarkerContent = "the taskto-node account and group were made by taskto node install\n"

var errUntrustedMarker = errors.New("the file that says the install made the taskto-node account is not a root-owned regular file of mode 0644 with one name and the expected content: look at it, then remove it by hand")

func writeGateMarker(path string) error {
	dir := filepath.Dir(path)
	if err := ensureRootDirectory(dir); err != nil {
		return err
	}
	return installRootFile(dir, filepath.Base(path), 0644, strings.NewReader(gateMarkerContent))
}

func readGateMarker(path string) (bool, error) {
	dirFD, err := openRootDirectory(filepath.Dir(path))
	switch {
	case errors.Is(err, unix.ENOENT):
		return false, nil
	case err != nil:
		return false, err
	}
	fd, err := unix.Openat(dirFD, filepath.Base(path), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	_ = unix.Close(dirFD)
	switch {
	case errors.Is(err, unix.ENOENT):
		return false, nil
	case err != nil:
		return false, errUntrustedMarker
	}
	defer func() { _ = unix.Close(fd) }()
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != 0 || st.Mode&07777 != 0644 || st.Nlink != 1 {
		return false, errUntrustedMarker
	}
	content := make([]byte, len(gateMarkerContent)+1)
	if n, err := unix.Read(fd, content); err != nil || string(content[:n]) != gateMarkerContent {
		return false, errUntrustedMarker
	}
	return true, nil
}

func removeGateMarker(path string) error {
	if made, err := readGateMarker(path); err != nil || !made {
		return err
	}
	_, err := removeRootFile(filepath.Dir(path), filepath.Base(path))
	return err
}
