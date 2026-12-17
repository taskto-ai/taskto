package nodes

import (
	"runtime"
	"time"

	"golang.org/x/sys/windows"
)

const (
	esContinuous     = 0x80000000
	esSystemRequired = 0x00000001
)

var setThreadExecutionState = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetThreadExecutionState")

var awakeState = func(state uintptr) {
	_, _, _ = setThreadExecutionState.Call(state)
}

func startAwake(func(time.Duration)) (func(), error) {
	held := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		awakeState(esContinuous | esSystemRequired)
		close(held)
		<-release
		awakeState(esContinuous)
	}()
	<-held
	return func() {
		close(release)
		<-done
	}, nil
}
