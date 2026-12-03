package nodes

import (
	"os/user"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

const gateGroupMarker = "/var/lib/taskto/node-gate-group"

func writeGroupMarker(path string, gid uint32) error {
	dir := filepath.Dir(path)
	if err := ensureRootDirectory(dir); err != nil {
		return err
	}
	return installRootFile(dir, filepath.Base(path), 0644, strings.NewReader(strconv.FormatUint(uint64(gid), 10)+"\n"))
}

func readGroupMarker(path string) (uint32, bool) {
	dirFD, err := openDirectoryNoLinks(filepath.Dir(path))
	if err != nil {
		return 0, false
	}
	fd, err := unix.Openat(dirFD, filepath.Base(path), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	_ = unix.Close(dirFD)
	if err != nil {
		return 0, false
	}
	defer func() { _ = unix.Close(fd) }()
	var st unix.Stat_t
	var buf [16]byte
	n, err := unix.Read(fd, buf[:])
	gid, parseErr := strconv.ParseUint(strings.TrimSpace(string(buf[:max(n, 0)])), 10, 32)
	if unix.Fstat(fd, &st) != nil || st.Uid != 0 || st.Mode&(unix.S_IFMT|0022) != unix.S_IFREG || err != nil || parseErr != nil {
		return 0, false
	}
	return uint32(gid), gid != 0
}

func groupGID(name string) (uint32, bool) {
	group, err := user.LookupGroup(name)
	if err != nil {
		return 0, false
	}
	gid, err := strconv.ParseUint(group.Gid, 10, 32)
	return uint32(gid), err == nil
}
