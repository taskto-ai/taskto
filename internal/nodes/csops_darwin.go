package nodes

import (
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	sysCsops   = 169
	csOpStatus = 0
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
