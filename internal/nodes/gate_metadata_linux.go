package nodes

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

const gateMetadataFD = gateSocketFD + 1
const gateMetadataSeals = unix.F_SEAL_SEAL | unix.F_SEAL_SHRINK | unix.F_SEAL_GROW | unix.F_SEAL_WRITE

func installGateMetadata(m supervisorMetadata) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if len(data) > supervisorMetadataLimit {
		return errors.New("gate metadata too large")
	}
	if _, err = decodeSupervisorMetadata(data); err != nil {
		return err
	}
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

func readGateMetadata() (supervisorMetadata, error) {
	var zero supervisorMetadata
	file := os.NewFile(uintptr(gateMetadataFD), "gate metadata")
	defer func() { _ = file.Close() }()
	var st unix.Stat_t
	var fs unix.Statfs_t
	seals, err := unix.FcntlInt(uintptr(gateMetadataFD), unix.F_GET_SEALS, 0)
	if err != nil || seals&gateMetadataSeals != gateMetadataSeals || unix.Fstat(gateMetadataFD, &st) != nil || st.Uid != 0 || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Size <= 0 || st.Size > supervisorMetadataLimit || unix.Fstatfs(gateMetadataFD, &fs) != nil || fs.Type != unix.TMPFS_MAGIC {
		return zero, errors.New("untrusted gate metadata descriptor")
	}
	data := make([]byte, int(st.Size))
	if _, err := file.ReadAt(data, 0); err != nil {
		return zero, fmt.Errorf("read gate metadata: %w", err)
	}
	return decodeSupervisorMetadata(data)
}
