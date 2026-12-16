package winproc

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"math"
	"os"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

var errPid = errors.New("not a process id")

func openProcess(pid int, access uint32) (windows.Handle, error) {
	if pid <= 0 || pid > math.MaxInt32 {
		return 0, errPid
	}
	return windows.OpenProcess(access, false, uint32(pid))
}

func closeHandle(h windows.Handle) { _ = windows.CloseHandle(h) }

func StartTime(pid int) (string, error) {
	h, err := openProcess(pid, windows.PROCESS_QUERY_LIMITED_INFORMATION)
	if err != nil {
		return "", err
	}
	defer closeHandle(h)
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return "", err
	}
	return strconv.FormatInt(created.Nanoseconds()/100, 10), nil
}

func Wait(pid int) bool {
	h, err := openProcess(pid, windows.SYNCHRONIZE)
	if err != nil {
		return false
	}
	defer closeHandle(h)
	event, err := windows.WaitForSingleObject(h, windows.INFINITE)
	return err == nil && event == windows.WAIT_OBJECT_0
}

func Running(pid int) bool {
	h, err := openProcess(pid, windows.SYNCHRONIZE)
	if err != nil {
		return false
	}
	defer closeHandle(h)
	event, err := windows.WaitForSingleObject(h, 0)
	return err == nil && event == uint32(windows.WAIT_TIMEOUT)
}

func WaitFor(pid int, limit time.Duration) bool {
	h, err := openProcess(pid, windows.SYNCHRONIZE)
	if err != nil {
		return true
	}
	defer closeHandle(h)
	event, err := windows.WaitForSingleObject(h, waitMillis(limit))
	return err == nil && event == windows.WAIT_OBJECT_0
}

var instance = sync.OnceValue(func() string {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return ""
	}
	created, err := StartTime(os.Getpid())
	if err != nil {
		return ""
	}
	return hex.EncodeToString(id[:]) + "." + created
})

func waitMillis(d time.Duration) uint32 {
	ms := d.Milliseconds()
	switch {
	case ms < 0:
		return 0
	case ms >= math.MaxUint32:
		return math.MaxUint32 - 1
	}
	return uint32(ms)
}

func Instance() string { return instance() }

func Interrupt(pid int) error {
	if pid <= 0 || pid > math.MaxInt32 {
		return errPid
	}
	return windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(pid))
}

func TerminateProcess(pid int) error {
	h, err := openProcess(pid, windows.PROCESS_TERMINATE)
	if err != nil {
		return nil
	}
	defer closeHandle(h)
	return windows.TerminateProcess(h, 1)
}

func Stop(job *Job, pid int, grace time.Duration) error {
	_ = Interrupt(pid)
	WaitFor(pid, grace)
	return job.Terminate()
}
