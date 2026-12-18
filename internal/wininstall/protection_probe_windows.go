package wininstall

import (
	"unsafe"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/winsupervisor"
)

const (
	threadSuspendResume = 0x0002
	threadSetContext    = 0x0010
)

var (
	processRights = []uint32{windows.PROCESS_VM_WRITE, windows.PROCESS_DUP_HANDLE, windows.PROCESS_QUERY_LIMITED_INFORMATION}
	threadRights  = []uint32{threadSuspendResume, threadSetContext}
)

func runningNodePID() (uint32, error) {
	reply, err := supervisorExchange([]byte{winsupervisor.NodeRequest})
	if err != nil {
		return 0, ErrDoctor
	}
	pid, ok := winsupervisor.DecodeNode(reply)
	if !ok || pid == 0 {
		return 0, ErrDoctor
	}
	return pid, nil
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
	defer windows.CloseHandle(snapshot)
	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	var ids []uint32
	for err = windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
		if entry.OwnerProcessID == pid {
			ids = append(ids, entry.ThreadID)
		}
	}
	if err != windows.ERROR_NO_MORE_FILES {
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

func protectedFrom(pid uint32, opensProcess func(uint32) bool, threads func(uint32) ([]uint32, error), opensThread func(uint32) bool) error {
	if opensProcess(pid) {
		return ErrDoctor
	}
	ids, err := threads(pid)
	if err != nil || len(ids) == 0 {
		return ErrDoctor
	}
	for _, id := range ids {
		if opensThread(id) {
			return ErrDoctor
		}
	}
	return nil
}

func inspectNodeProtection() error {
	pid, err := runningNodePID()
	if err != nil {
		return err
	}
	return protectedFrom(pid, opensProcess, processThreads, opensThread)
}
