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
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	gateStatusName    = "status.json"
	gateStatusLimit   = 1024
	gateStatusRefresh = 5 * time.Minute
	gateStatusStale   = 15 * time.Minute
	gateStatusSkew    = 5 * time.Minute
)

type TunnelCode string

const (
	TunnelUnpaired       TunnelCode = "unpaired"
	TunnelRecordUnusable TunnelCode = "record_unusable"
	TunnelConnecting     TunnelCode = "connecting"
	TunnelConnected      TunnelCode = "connected"
	TunnelRetrying       TunnelCode = "retrying"
	TunnelRevoked        TunnelCode = "revoked"
	TunnelAccountOff     TunnelCode = "account_disabled"
	TunnelNoWorkspaces   TunnelCode = "no_workspaces"
	TunnelProtocol       TunnelCode = "protocol"
)

var tunnelCodes = []TunnelCode{
	TunnelUnpaired, TunnelRecordUnusable, TunnelConnecting, TunnelConnected, TunnelRetrying,
	TunnelRevoked, TunnelAccountOff, TunnelNoWorkspaces, TunnelProtocol,
}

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

type GateStatus struct {
	Server  string
	Tunnel  TunnelCode
	Written time.Time
}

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

type gateStatusKeeper struct {
	write  func(GateStatus) error
	report func(string)
	now    func() time.Time
	every  time.Duration

	mu     sync.Mutex
	server string
	code   TunnelCode
}

func newGateStatusKeeper(write func(GateStatus) error, report func(string), now func() time.Time) *gateStatusKeeper {
	return &gateStatusKeeper{write: write, report: report, now: now, every: gateStatusRefresh}
}

func (k *gateStatusKeeper) note(server string, code TunnelCode) {
	if k == nil {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.code == code && k.server == server {
		return
	}
	k.server, k.code = server, code
	k.publish()
}

func (k *gateStatusKeeper) publish() {
	if err := k.write(GateStatus{Server: k.server, Tunnel: k.code, Written: k.now()}); err != nil {
		k.report("the status file could not be written")
	}
}

func (k *gateStatusKeeper) keep(stop <-chan struct{}) {
	if k == nil {
		return
	}
	ticker := time.NewTicker(k.every)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			k.mu.Lock()
			if k.code != "" {
				k.publish()
			}
			k.mu.Unlock()
		}
	}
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
