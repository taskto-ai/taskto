package nodes

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"

	"golang.org/x/sys/unix"
)

const gateMetadataFD = gateSocketFD + 1
const gateNodePIDBytes = 4
const gateMetadataSeals = unix.F_SEAL_SEAL | unix.F_SEAL_SHRINK | unix.F_SEAL_GROW | unix.F_SEAL_WRITE

type gateMetadata struct {
	supervisorMetadata
	NodePID int32
}

func installGateMetadata(m gateMetadata) error {
	data, err := json.Marshal(m.supervisorMetadata)
	if err != nil {
		return err
	}
	if len(data)+gateNodePIDBytes > supervisorMetadataLimit {
		return errors.New("gate metadata too large")
	}
	if _, err = decodeSupervisorMetadata(data); err != nil {
		return err
	}
	if m.NodePID <= 0 {
		return errors.New("invalid gate node process ID")
	}
	data = append(binary.BigEndian.AppendUint32(nil, uint32(m.NodePID)), data...)
	fd, err := unix.MemfdCreate("taskto-gate-metadata", unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	if err != nil {
		return fmt.Errorf("create gate metadata: %w", err)
	}
	defer func() { _ = unix.Close(fd) }()
	if n, writeErr := unix.Write(fd, data); writeErr != nil || n != len(data) {
		err = writeErr
		if err == nil {
			err = io.ErrShortWrite
		}
		return fmt.Errorf("write gate metadata: %w", err)
	}
	if _, err = unix.FcntlInt(uintptr(fd), unix.F_ADD_SEALS, gateMetadataSeals); err != nil {
		return fmt.Errorf("seal gate metadata: %w", err)
	}
	if err := unix.Dup3(fd, gateMetadataFD, 0); err != nil {
		return fmt.Errorf("install gate metadata: %w", err)
	}
	return nil
}

func readGateMetadata() (gateMetadata, error) {
	var zero gateMetadata
	file := os.NewFile(uintptr(gateMetadataFD), "gate metadata")
	defer func() { _ = file.Close() }()
	var st unix.Stat_t
	var fs unix.Statfs_t
	seals, err := unix.FcntlInt(uintptr(gateMetadataFD), unix.F_GET_SEALS, 0)
	if err != nil || seals&gateMetadataSeals != gateMetadataSeals || unix.Fstat(gateMetadataFD, &st) != nil || st.Uid != 0 || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Size <= gateNodePIDBytes || st.Size > supervisorMetadataLimit || unix.Fstatfs(gateMetadataFD, &fs) != nil || fs.Type != unix.TMPFS_MAGIC {
		return zero, errors.New("untrusted gate metadata descriptor")
	}
	data := make([]byte, int(st.Size))
	if _, err := file.ReadAt(data, 0); err != nil {
		return zero, fmt.Errorf("read gate metadata: %w", err)
	}
	nodePID := binary.BigEndian.Uint32(data)
	if nodePID == 0 || nodePID > math.MaxInt32 {
		return zero, errors.New("invalid gate node process ID")
	}
	metadata, err := decodeSupervisorMetadata(data[gateNodePIDBytes:])
	if err != nil {
		return zero, err
	}
	return gateMetadata{metadata, int32(nodePID)}, nil
}
