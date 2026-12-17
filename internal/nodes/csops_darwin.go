package nodes

import (
	"encoding/hex"
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	sysCsops    = 169
	csOpStatus  = 0
	csOpCDHash  = 5
	cdhashBytes = 20
)

func codeSigningStatus(pid int) (uint32, error) {
	var status uint32
	_, _, errno := syscall.Syscall6(sysCsops, uintptr(pid), csOpStatus, uintptr(unsafe.Pointer(&status)), unsafe.Sizeof(status), 0, 0)
	if errno != 0 {
		return 0, fmt.Errorf("csops: %w", errno)
	}
	return status, nil
}

func processTraced(pid int) (bool, error) {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return false, err
	}
	return info.Proc.P_flag&pTraced != 0, nil
}

func processStarted(pid int) (unix.Timeval, error) {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return unix.Timeval{}, err
	}
	return info.Proc.P_starttime, nil
}

func processCDHash(pid int) (string, error) {
	var hash [cdhashBytes]byte
	_, _, errno := syscall.Syscall6(sysCsops, uintptr(pid), csOpCDHash, uintptr(unsafe.Pointer(&hash[0])), cdhashBytes, 0, 0)
	if errno != 0 {
		return "", fmt.Errorf("csops: %w", errno)
	}
	return hex.EncodeToString(hash[:]), nil
}
