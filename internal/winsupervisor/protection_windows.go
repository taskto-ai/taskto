package winsupervisor

import (
	"errors"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	ProtectionRequest = 'P'

	ProtectionNone    = '0'
	ProtectionHolds   = '1'
	ProtectionBroken  = '2'
	ProtectionUnknown = '3'

	threadSuspendResume = 0x0002
	threadSetContext    = 0x0010
)

var (
	processRights = []uint32{windows.PROCESS_VM_WRITE, windows.PROCESS_DUP_HANDLE, windows.PROCESS_QUERY_LIMITED_INFORMATION}
	threadRights  = []uint32{threadSuspendResume, threadSetContext}
)

func DecodeProtection(reply []byte) (byte, bool) {
	if len(reply) != 2 || reply[0] != ProtectionRequest || reply[1] < ProtectionNone || reply[1] > ProtectionUnknown {
		return 0, false
	}
	return reply[1], true
}

func protectionReply() []byte {
	probe := health.probe.Load()
	if probe == nil || !health.node.Load() {
		return []byte{ProtectionRequest, ProtectionNone}
	}
	return []byte{ProtectionRequest, (*probe)()}
}

func ProbeNodeAccess(person windows.Token, pid uint32) byte {
	var token windows.Token
	if windows.DuplicateTokenEx(person, windows.TOKEN_IMPERSONATE|windows.TOKEN_QUERY, nil, windows.SecurityImpersonation, windows.TokenImpersonation, &token) != nil {
		return ProtectionUnknown
	}
	defer token.Close()
	result := make(chan byte, 1)
	go func() {
		runtime.LockOSThread()
		if windows.SetThreadToken(nil, token) != nil {
			runtime.UnlockOSThread()
			result <- ProtectionUnknown
			return
		}
		answer := probeAccess(pid, opensProcess, processThreads, opensThread)
		if windows.RevertToSelf() != nil {
			result <- ProtectionUnknown
			return
		}
		runtime.UnlockOSThread()
		result <- answer
	}()
	return <-result
}

func probeAccess(pid uint32, process func(uint32) bool, threads func(uint32) ([]uint32, error), thread func(uint32) bool) byte {
	if process(pid) {
		return ProtectionBroken
	}
	ids, err := threads(pid)
	if err != nil || len(ids) == 0 {
		return ProtectionUnknown
	}
	for _, id := range ids {
		if thread(id) {
			return ProtectionBroken
		}
	}
	return ProtectionHolds
}

func opensProcess(pid uint32) bool {
	for _, right := range processRights {
		h, err := windows.OpenProcess(right, false, pid)
		if err == nil {
			_ = windows.CloseHandle(h)
			return true
		}
	}
	return false
}

func processThreads(pid uint32) ([]uint32, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = windows.CloseHandle(snapshot) }()
	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	var ids []uint32
	for err = windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
		if entry.OwnerProcessID == pid {
			ids = append(ids, entry.ThreadID)
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, err
	}
	return ids, nil
}

func opensThread(id uint32) bool {
	for _, right := range threadRights {
		h, err := windows.OpenThread(right, false, id)
		if err == nil {
			_ = windows.CloseHandle(h)
			return true
		}
	}
	return false
}
