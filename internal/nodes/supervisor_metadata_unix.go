//go:build linux || darwin

package nodes

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

const supervisorMetadataLimit = 4096
const gateMetadataFingerprintEnv = "TASKTO_GATE_METADATA_FINGERPRINT"

type supervisorMetadata struct {
	GateUID  uint32 `json:"gate_uid"`
	GateGID  uint32 `json:"gate_gid"`
	NodeUID  uint32 `json:"node_uid"`
	NodeGID  uint32 `json:"node_gid"`
	NodeHome string `json:"node_home"`
}

func (m supervisorMetadata) fingerprint() string {
	fields := fmt.Sprintf("%d:%d:%d:%d:%s", m.GateUID, m.GateGID, m.NodeUID, m.NodeGID, m.NodeHome)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fields)))
}

func readSupervisorMetadataAt(path string) (supervisorMetadata, error) {
	data, err := readRootFileAt(path, supervisorMetadataLimit)
	if err != nil {
		return supervisorMetadata{}, err
	}
	return decodeSupervisorMetadata(data)
}

func readRootFileAt(path string, limit int) ([]byte, error) {
	var result []byte
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return result, errors.New("invalid supervisor metadata path")
	}
	fd, err := unix.Open("/", pathOpenFlag|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return result, fmt.Errorf("open supervisor metadata root: %w", err)
	}
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	for i, part := range parts {
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil || st.Uid != 0 || st.Mode&0022 != 0 {
			_ = unix.Close(fd)
			return result, errors.New("untrusted supervisor metadata directory")
		}
		flags := unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK
		if i < len(parts)-1 {
			flags |= pathOpenFlag | unix.O_DIRECTORY
		} else {
			flags |= unix.O_RDONLY
		}
		next, openErr := unix.Openat(fd, part, flags, 0)
		_ = unix.Close(fd)
		if openErr != nil {
			return result, fmt.Errorf("open supervisor metadata: %w", openErr)
		}
		fd = next
	}
	file := os.NewFile(uintptr(fd), "supervisor metadata")
	defer func() { _ = file.Close() }()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != 0 || st.Mode&0022 != 0 {
		return result, errors.New("untrusted supervisor metadata file")
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil {
		return result, fmt.Errorf("read supervisor metadata: %w", err)
	}
	if len(data) > limit {
		return result, errors.New("supervisor metadata too large")
	}
	return data, nil
}

func decodeSupervisorMetadata(data []byte) (supervisorMetadata, error) {
	var result supervisorMetadata
	dec := json.NewDecoder(bytes.NewReader(data))
	token, err := dec.Token()
	if err != nil || token != json.Delim('{') {
		return result, errors.New("invalid supervisor metadata")
	}
	seen := make(map[string]bool)
	for dec.More() {
		token, err = dec.Token()
		key, ok := token.(string)
		if err != nil || !ok || seen[key] {
			return result, errors.New("invalid supervisor metadata field")
		}
		seen[key] = true
		switch key {
		case "gate_uid":
			err = dec.Decode(&result.GateUID)
		case "gate_gid":
			err = dec.Decode(&result.GateGID)
		case "node_uid":
			err = dec.Decode(&result.NodeUID)
		case "node_gid":
			err = dec.Decode(&result.NodeGID)
		case "node_home":
			err = dec.Decode(&result.NodeHome)
		default:
			return result, errors.New("unknown supervisor metadata field")
		}
		if err != nil {
			return supervisorMetadata{}, errors.New("invalid supervisor metadata value")
		}
	}
	if _, err = dec.Token(); err != nil {
		return supervisorMetadata{}, errors.New("invalid supervisor metadata object")
	}
	if _, err = dec.Token(); err != io.EOF || len(seen) != 5 {
		return supervisorMetadata{}, errors.New("invalid supervisor metadata contents")
	}
	if result.GateUID == 0 || result.GateGID == 0 || result.NodeUID == 0 || result.NodeGID == 0 || result.GateUID == ^uint32(0) || result.GateGID == ^uint32(0) || result.NodeUID == ^uint32(0) || result.NodeGID == ^uint32(0) || result.GateUID == result.NodeUID || result.GateGID == result.NodeGID || !filepath.IsAbs(result.NodeHome) || filepath.Clean(result.NodeHome) != result.NodeHome || result.NodeHome == "/" || strings.ContainsRune(result.NodeHome, 0) {
		return supervisorMetadata{}, errors.New("invalid supervisor metadata identity or home")
	}
	return result, nil
}

func (m supervisorMetadata) launches(gateUID, gateGID, nodeUID, nodeGID uint32, home string) bool {
	return m.GateUID == gateUID && m.GateGID == gateGID && m.NodeUID == nodeUID && m.NodeGID == nodeGID && m.NodeHome == home
}
