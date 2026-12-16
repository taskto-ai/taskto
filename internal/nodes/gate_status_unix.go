//go:build linux || darwin

package nodes

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"golang.org/x/sys/unix"
)

const (
	gateStatusName  = "status.json"
	gateStatusLimit = 1024
	gateStatusStale = 15 * time.Minute
	gateStatusSkew  = 5 * time.Minute
)

type StatusState string

const (
	StatusCurrent    StatusState = "current"
	StatusStale      StatusState = "stale"
	StatusMissing    StatusState = "missing"
	StatusInvalid    StatusState = "invalid"
	StatusNeedsRoot  StatusState = "needs-root"
	StatusNotChecked StatusState = "not-checked"
)

var errGateStatus = errors.New("the gate's status file is not usable")

func (s GateStatus) encode() ([]byte, error) {
	return json.Marshal(struct {
		Server  string     `json:"server"`
		Tunnel  TunnelCode `json:"tunnel"`
		Written string     `json:"written"`
	}{s.Server, s.Tunnel, s.Written.UTC().Format(time.RFC3339)})
}

func parseGateStatus(data []byte) (GateStatus, error) {
	fields, err := strictObject(data, errGateStatus)
	if err != nil || len(fields) != 3 {
		return GateStatus{}, errGateStatus
	}
	var server, tunnel, written string
	for name, target := range map[string]*string{"server": &server, "tunnel": &tunnel, "written": &written} {
		raw, ok := fields[name]
		if !ok || len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, target) != nil {
			return GateStatus{}, errGateStatus
		}
	}
	at, err := time.Parse(time.RFC3339, written)
	if err != nil || at.UTC().Format(time.RFC3339) != written || !slices.Contains(tunnelCodes, TunnelCode(tunnel)) {
		return GateStatus{}, errGateStatus
	}
	if server != "" && validPairServer(server) != nil {
		return GateStatus{}, errGateStatus
	}
	return GateStatus{Server: server, Tunnel: TunnelCode(tunnel), Written: at.UTC()}, nil
}

func writeGateStatus(state *os.File, status GateStatus) error {
	data, err := status.encode()
	if err != nil {
		return err
	}
	dir := int(state.Fd())
	syncFD, err := unix.Openat(dir, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(syncFD) }()
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return err
	}
	temp := ".status-" + hex.EncodeToString(random[:])
	fd, err := unix.Openat(dir, temp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), "gate status temporary file")
	err = file.Chmod(0600)
	if err == nil {
		_, err = file.Write(data)
	}
	if err == nil {
		err = syncFile(file)
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = unix.Renameat(dir, temp, dir, gateStatusName)
	}
	if err != nil {
		_ = unix.Unlinkat(dir, temp, 0)
		return err
	}
	return syncDirectory(syncFD)
}

func productionGateStatus(uid, gid uint32, report func(string)) *gateStatusKeeper {
	return newGateStatusKeeper(func(status GateStatus) error {
		state, err := openGateStateAt(GateStatePath, uid, gid)
		if err != nil {
			return err
		}
		defer func() { _ = state.Close() }()
		return writeGateStatus(state, status)
	}, report, time.Now)
}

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
