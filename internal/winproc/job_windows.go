package winproc

import (
	"errors"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var ErrLaunch = errors.New("unsafe Windows process launch")

var (
	kernel32                      = windows.NewLazySystemDLL("kernel32.dll")
	procSetInformationJobObject   = kernel32.NewProc("SetInformationJobObject")
	procQueryInformationJobObject = kernel32.NewProc("QueryInformationJobObject")
)

func setJobInformation(job windows.Handle, class uint32, info unsafe.Pointer, size uintptr) error {
	ok, _, err := procSetInformationJobObject.Call(uintptr(job), uintptr(class), uintptr(info), size)
	if ok == 0 {
		return err
	}
	return nil
}

func queryJobInformation(job windows.Handle, class uint32, info unsafe.Pointer, size uintptr) error {
	ok, _, err := procQueryInformationJobObject.Call(uintptr(job), uintptr(class), uintptr(info), size, 0)
	if ok == 0 {
		return err
	}
	return nil
}

type Limits struct {
	Processes uint32
	Memory    uintptr
}

const cliRestrictions = windows.JOB_OBJECT_UILIMIT_HANDLES | windows.JOB_OBJECT_UILIMIT_DESKTOP |
	windows.JOB_OBJECT_UILIMIT_EXITWINDOWS | windows.JOB_OBJECT_UILIMIT_SYSTEMPARAMETERS |
	windows.JOB_OBJECT_UILIMIT_GLOBALATOMS | windows.JOB_OBJECT_UILIMIT_WRITECLIPBOARD

func newJob(limits Limits, browser bool) (windows.Handle, error) {
	if limits.Processes == 0 || limits.Memory == 0 {
		return 0, ErrLaunch
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS | windows.JOB_OBJECT_LIMIT_JOB_MEMORY
	info.BasicLimitInformation.ActiveProcessLimit = limits.Processes
	info.JobMemoryLimit = limits.Memory
	err = setJobInformation(job, windows.JobObjectExtendedLimitInformation, unsafe.Pointer(&info), unsafe.Sizeof(info))
	if err == nil && !browser {
		ui := uint32(cliRestrictions)
		err = setJobInformation(job, windows.JobObjectBasicUIRestrictions, unsafe.Pointer(&ui), unsafe.Sizeof(ui))
	}
	if err != nil {
		_ = windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

type Identity struct {
	PID     uint32
	Created windows.Filetime
}

func Identify(process windows.Handle, pid uint32) (Identity, error) {
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(process, &creation, &exit, &kernel, &user); err != nil {
		return Identity{}, err
	}
	return Identity{PID: pid, Created: creation}, nil
}

type Tree struct {
	id      Identity
	process windows.Handle
	done    chan struct{}
	exit    uint32
	err     error
	mu      sync.Mutex
	job     windows.Handle
}

func (t *Tree) Identity() Identity { return t.id }

func (t *Tree) reap() {
	defer close(t.done)
	defer closeHandle(t.process)
	result, err := windows.WaitForSingleObject(t.process, windows.INFINITE)
	if err != nil {
		t.err = err
		return
	}
	if result != windows.WAIT_OBJECT_0 {
		t.err = ErrLaunch
		return
	}
	t.err = windows.GetExitCodeProcess(t.process, &t.exit)
}

func (t *Tree) Wait() (uint32, error) {
	<-t.done
	return t.exit, t.err
}

func (t *Tree) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.closeJob()
}

func (t *Tree) closeJob() error {
	if t.job == 0 {
		return nil
	}
	err := windows.CloseHandle(t.job)
	if err == nil {
		t.job = 0
	}
	return err
}

func (t *Tree) Stop(grace time.Duration) error {
	select {
	case <-t.done:
	case <-time.After(grace):
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.job == 0 {
		return nil
	}
	err := windows.TerminateJobObject(t.job, 1)
	if err == nil {
		err = WaitEmpty(t.job, time.Now().Add(5*time.Second))
	}
	return errors.Join(err, t.closeJob())
}

type basicAccounting struct {
	TotalUserTime, TotalKernelTime, ThisPeriodTotalUserTime, ThisPeriodTotalKernelTime int64
	TotalPageFaultCount, TotalProcesses, ActiveProcesses, TotalTerminatedProcesses     uint32
}

func activeProcesses(job windows.Handle) (uint32, error) {
	var accounting basicAccounting
	if err := queryJobInformation(job, windows.JobObjectBasicAccountingInformation, unsafe.Pointer(&accounting), unsafe.Sizeof(accounting)); err != nil {
		return 0, err
	}
	return accounting.ActiveProcesses, nil
}

func WaitEmpty(job windows.Handle, deadline time.Time) error {
	for {
		active, err := activeProcesses(job)
		if err != nil {
			return err
		}
		if active == 0 {
			return nil
		}
		if !time.Now().Before(deadline) {
			return windows.ERROR_TIMEOUT
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func closeHandle(h windows.Handle) { _ = windows.CloseHandle(h) }
