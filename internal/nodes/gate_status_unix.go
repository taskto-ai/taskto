//go:build linux || darwin

package nodes

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"time"

	"golang.org/x/sys/unix"
)

const (
	gateStatusName  = "status.json"
	gateStatusLimit = 1024
)

var errGateStatus = errors.New("the gate's status file is not usable")

func (s GateStatus) encode() ([]byte, error) {
	return json.Marshal(struct {
		Server  string     `json:"server"`
		Tunnel  TunnelCode `json:"tunnel"`
		Written string     `json:"written"`
		Node    int64      `json:"node,omitempty"`
	}{s.Server, s.Tunnel, s.Written.UTC().Format(time.RFC3339), s.Node})
}

func parseGateStatus(data []byte) (GateStatus, error) {
	fields, err := strictObject(data, errGateStatus)
	if err != nil {
		return GateStatus{}, errGateStatus
	}
	var node int64
	if raw, named := fields["node"]; named {
		if json.Unmarshal(raw, &node) != nil || node <= 0 {
			return GateStatus{}, errGateStatus
		}
		delete(fields, "node")
	}
	if len(fields) != 3 {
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
	return GateStatus{Server: server, Tunnel: TunnelCode(tunnel), Written: at.UTC(), Node: node}, nil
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
