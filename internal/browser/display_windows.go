package browser

import (
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/privcheck"
)

var (
	user32      = windows.NewLazySystemDLL("user32.dll")
	station     = user32.NewProc("GetProcessWindowStation")
	desktop     = user32.NewProc("GetThreadDesktop")
	objectInfo  = user32.NewProc("GetUserObjectInformationW")
	sessionInfo = windows.NewLazySystemDLL("wtsapi32.dll").NewProc("WTSQuerySessionInformationW")
)

func objectName(handle uintptr) string {
	const uoiName = 2
	var buf [128]uint16
	var size uint32
	ok, _, _ := objectInfo.Call(handle, uoiName, uintptr(unsafe.Pointer(&buf[0])), unsafe.Sizeof(buf), uintptr(unsafe.Pointer(&size)))
	if ok == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:])
}

func interactiveDesktop(id, state uint32, stationName, desktopName string) bool {
	return id != 0 && id != ^uint32(0) && state == windows.WTSActive &&
		strings.EqualFold(stationName, "WinSta0") && strings.EqualFold(desktopName, "Default")
}

func windowsDisplay() bool {
	id, err := privcheck.Session(windows.GetCurrentProcessToken())
	if err != nil || id == 0 || id == ^uint32(0) {
		return false
	}
	const wtsConnectState = 8
	var state *uint32
	var size uint32
	ok, _, _ := sessionInfo.Call(0, uintptr(id), wtsConnectState, uintptr(unsafe.Pointer(&state)), uintptr(unsafe.Pointer(&size)))
	if ok == 0 || state == nil {
		return false
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(state)))
	if size != 4 {
		return false
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	ws, _, _ := station.Call()
	desk, _, _ := desktop.Call(uintptr(windows.GetCurrentThreadId()))
	return interactiveDesktop(id, *state, objectName(ws), objectName(desk))
}

func WindowsDisplay() bool { return windowsDisplay() }
