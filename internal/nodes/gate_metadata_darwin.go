package nodes

import (
	"errors"
	"fmt"
	"syscall"

	"golang.org/x/sys/unix"
)

const gateMetadataFD = gateSocketFD + 1

var errGateMetadataDescriptor = errors.New("untrusted gate metadata descriptor")

func installGateMetadata(m gateMetadata) error {
	data, err := encodeGateMetadata(m)
	if err != nil {
		return err
	}
	syscall.ForkLock.Lock()
	var ends [2]int
	err = unix.Pipe(ends[:])
	if err == nil {
		unix.CloseOnExec(ends[0])
		unix.CloseOnExec(ends[1])
	}
	syscall.ForkLock.Unlock()
	if err != nil {
		return fmt.Errorf("create gate metadata: %w", err)
	}
	defer func() { _ = unix.Close(ends[0]) }()
	n, writeErr := unix.Write(ends[1], data)
	closeErr := unix.Close(ends[1])
	if writeErr != nil || n != len(data) || closeErr != nil {
		return errors.New("write gate metadata")
	}
	if err := unix.Dup2(ends[0], gateMetadataFD); err != nil {
		return fmt.Errorf("install gate metadata: %w", err)
	}
	return nil
}

func readGateMetadata() (gateMetadata, error) {
	var zero gateMetadata
	defer func() { _ = unix.Close(gateMetadataFD) }()
	if !descriptorIsPipe(gateMetadataFD) {
		return zero, errGateMetadataDescriptor
	}
	if err := unix.SetNonblock(gateMetadataFD, true); err != nil {
		return zero, errGateMetadataDescriptor
	}
	data := make([]byte, 0, supervisorMetadataLimit+1)
	buf := make([]byte, supervisorMetadataLimit+1)
	for {
		n, err := unix.Read(gateMetadataFD, buf[:supervisorMetadataLimit+1-len(data)])
		switch {
		case errors.Is(err, unix.EINTR):
			continue
		case err != nil:
			return zero, errGateMetadataDescriptor
		case n == 0:
			return decodeGateMetadata(data)
		}
		data = append(data, buf[:n]...)
		if len(data) > supervisorMetadataLimit {
			return zero, errGateMetadataDescriptor
		}
	}
}
