package nodes

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	procPathFlavor          = 11
	procUniqueFlavor        = 17
	procPathBuffer          = 4096
	procUniqueSize          = 56
	procUniqueVersionOffset = 32
	procArgumentsMax        = 16
	procArgumentsLimit      = 1 << 20
)

var errProcessArguments = errors.New("the process's arguments are not in the expected form")

func procInfo(pid int, flavor int, buffer []byte) error {
	_, _, errno := syscall.Syscall6(syscall.SYS_PROC_INFO, procInfoCallPidInfo, uintptr(pid), uintptr(flavor), 0, uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)))
	if errno != 0 {
		return fmt.Errorf("proc_info: %w", errno)
	}
	return nil
}

func processPath(pid int) (string, error) {
	buffer := make([]byte, procPathBuffer)
	if err := procInfo(pid, procPathFlavor, buffer); err != nil {
		return "", err
	}
	end := bytes.IndexByte(buffer, 0)
	if end <= 0 {
		return "", errors.New("the process has no executable path")
	}
	return string(buffer[:end]), nil
}

func processPIDVersion(pid int) (uint32, error) {
	buffer := make([]byte, procUniqueSize)
	if err := procInfo(pid, procUniqueFlavor, buffer); err != nil {
		return 0, err
	}
	version := binary.NativeEndian.Uint32(buffer[procUniqueVersionOffset:])
	if version == 0 {
		return 0, errors.New("the process has no pid version")
	}
	return version, nil
}

func processArguments(pid int) (string, []string, error) {
	raw, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return "", nil, err
	}
	return parseProcessArguments(raw)
}

func parseProcessArguments(raw []byte) (string, []string, error) {
	if len(raw) < 4 || len(raw) > procArgumentsLimit {
		return "", nil, errProcessArguments
	}
	count := int(binary.NativeEndian.Uint32(raw))
	if count < 1 || count > procArgumentsMax {
		return "", nil, errProcessArguments
	}
	rest := raw[4:]
	end := bytes.IndexByte(rest, 0)
	if end <= 0 {
		return "", nil, errProcessArguments
	}
	path := string(rest[:end])
	rest = bytes.TrimLeft(rest[end:], "\x00")
	argv := make([]string, 0, count)
	for range count {
		end = bytes.IndexByte(rest, 0)
		if end < 0 {
			return "", nil, errProcessArguments
		}
		argv = append(argv, string(rest[:end]))
		rest = rest[end+1:]
	}
	return path, argv, nil
}
