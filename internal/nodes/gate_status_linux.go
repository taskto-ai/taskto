package nodes

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

func readGateStatusAt(dir string, m supervisorMetadata, ancestors func(string) error, now time.Time) (GateStatus, StatusState) {
	path := filepath.Join(dir, gateStatusName)
	if err := checkGateStateEntryWith(dir, m, unix.S_IFDIR, 0700, ancestors); err != nil {
		return GateStatus{}, StatusInvalid
	}
	var seen unix.Stat_t
	if err := unix.Lstat(path, &seen); errors.Is(err, unix.ENOENT) {
		return GateStatus{}, StatusMissing
	}
	if err := checkGateStateEntryWith(path, m, unix.S_IFREG, 0600, ancestors); err != nil {
		return GateStatus{}, StatusInvalid
	}
	data, err := readGateStatusFile(path, m, seen)
	if err != nil {
		return GateStatus{}, StatusInvalid
	}
	status, err := parseGateStatus(data)
	if err != nil || status.Written.After(now.Add(gateStatusSkew)) {
		return GateStatus{}, StatusInvalid
	}
	if now.Sub(status.Written) > gateStatusStale {
		return status, StatusStale
	}
	return status, StatusCurrent
}

func readGateStatusFile(path string, m supervisorMetadata, seen unix.Stat_t) ([]byte, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), "gate status")
	defer func() { _ = file.Close() }()
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != m.GateUID || st.Gid != m.GateGID || st.Mode&07777 != 0600 || st.Nlink != 1 || st.Size == 0 || st.Size > gateStatusLimit || st.Ino != seen.Ino || st.Dev != seen.Dev {
		return nil, errGateStatus
	}
	data, err := io.ReadAll(io.LimitReader(file, gateStatusLimit+1))
	if err != nil || len(data) > gateStatusLimit {
		return nil, errGateStatus
	}
	return data, nil
}
