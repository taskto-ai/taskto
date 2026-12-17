package nodes

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	procInfoCallPidInfo = 2
	procPidListFDs      = 1
	procFDInfoSize      = 8
	firstDescriptorRoom = 256
	maxDescriptorRoom   = 1 << 24
)

func openDescriptors() ([]int, error) {
	pid := uintptr(os.Getpid())
	for room := firstDescriptorRoom; room <= maxDescriptorRoom; room *= 2 {
		buf := make([]byte, room*procFDInfoSize)
		n, _, errno := syscall.Syscall6(syscall.SYS_PROC_INFO, procInfoCallPidInfo, pid, procPidListFDs, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if errno != 0 {
			return nil, fmt.Errorf("list open descriptors: %w", errno)
		}
		if int(n) >= len(buf) {
			continue
		}
		fds := make([]int, 0, int(n)/procFDInfoSize)
		for offset := 0; offset+procFDInfoSize <= int(n); offset += procFDInfoSize {
			fds = append(fds, int(binary.NativeEndian.Uint32(buf[offset:])))
		}
		return fds, nil
	}
	return nil, errors.New("list open descriptors: too many")
}

func markGateDescriptorsCloseOnExec() error {
	fds, err := openDescriptors()
	if err != nil {
		return err
	}
	for _, fd := range fds {
		if fd <= gateSocketFD {
			continue
		}
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, unix.FD_CLOEXEC); err != nil && !errors.Is(err, unix.EBADF) {
			return fmt.Errorf("mark gate descriptors close-on-exec: %w", err)
		}
	}
	for _, fd := range []int{gatePairRequestFD, gatePairReplyFD} {
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, 0); err != nil {
			return fmt.Errorf("keep gate pairing descriptor: %w", err)
		}
	}
	return verifyGateDescriptors()
}

func verifyGateDescriptors() error {
	fds, err := openDescriptors()
	if err != nil {
		return err
	}
	for _, fd := range fds {
		if fd <= gateMetadataFD || fd == gatePairRequestFD || fd == gatePairReplyFD {
			continue
		}
		flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		if errors.Is(err, unix.EBADF) {
			continue
		}
		if err != nil || flags&unix.FD_CLOEXEC == 0 {
			return errors.New("gate descriptor would stay open across the exec")
		}
	}
	return nil
}
