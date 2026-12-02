package nodes

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// GateStatePath is also the fixed path the node must test for inaccessibility.
const GateStatePath = "/var/lib/taskto/node-gate"
const gateCredentialName = "credential"

var errGateState = errors.New("untrusted or unavailable gate state")

// openGateStateAt is internal preparation for the gate runtime. The caller must
// obtain the expected identity from trusted supervisor metadata.
func openGateStateAt(path string, uid, gid uint32) (*os.File, error) {
	if uid == 0 || gid == 0 || uid == ^uint32(0) || gid == ^uint32(0) || int64(unix.Getuid()) != int64(uid) || int64(unix.Geteuid()) != int64(uid) || int64(unix.Getgid()) != int64(gid) || int64(unix.Getegid()) != int64(gid) || !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return nil, errGateState
	}
	groups, err := unix.Getgroups()
	if err != nil || len(groups) != 0 {
		return nil, errGateState
	}
	fd, err := unix.Open("/", unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errGateState
	}
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	for _, part := range parts {
		var st unix.Stat_t
		if unix.Fstat(fd, &st) != nil || st.Uid != 0 || st.Mode&0022 != 0 {
			_ = unix.Close(fd)
			return nil, errGateState
		}
		next, e := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		_ = unix.Close(fd)
		if e != nil {
			return nil, errGateState
		}
		fd = next
	}
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Uid != uid || st.Gid != gid || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Mode&07777 != 0700 {
		_ = unix.Close(fd)
		return nil, errGateState
	}
	return os.NewFile(uintptr(fd), "gate state"), nil
}

// openGateCredential opens only an existing private regular file, relative to
// the validated directory descriptor. It never creates or reads the credential.
func openGateCredential(state *os.File, uid, gid uint32) (*os.File, error) {
	if state == nil || uid == 0 || gid == 0 || int64(unix.Getuid()) != int64(uid) || int64(unix.Geteuid()) != int64(uid) || int64(unix.Getgid()) != int64(gid) || int64(unix.Getegid()) != int64(gid) {
		return nil, errGateState
	}
	groups, err := unix.Getgroups()
	if err != nil || len(groups) != 0 {
		return nil, errGateState
	}
	var dir unix.Stat_t
	if unix.Fstat(int(state.Fd()), &dir) != nil || dir.Mode&unix.S_IFMT != unix.S_IFDIR || dir.Uid != uid || dir.Gid != gid || dir.Mode&07777 != 0700 {
		return nil, errGateState
	}
	fd, err := unix.Openat(int(state.Fd()), gateCredentialName, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errGateState
	}
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != uid || st.Gid != gid || st.Mode&07777 != 0600 || st.Nlink != 1 {
		_ = unix.Close(fd)
		return nil, errGateState
	}
	return os.NewFile(uintptr(fd), "gate credential"), nil
}
