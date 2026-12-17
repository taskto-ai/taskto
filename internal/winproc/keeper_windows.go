package winproc

import (
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	keeperMu  sync.Mutex
	keeperJob windows.Handle
)

func EndChildrenWithThisProcess() error {
	keeperMu.Lock()
	defer keeperMu.Unlock()
	if keeperJob != 0 {
		return nil
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	err = setJobInformation(job, windows.JobObjectExtendedLimitInformation, unsafe.Pointer(&info), unsafe.Sizeof(info))
	if err == nil {
		err = windows.AssignProcessToJobObject(job, windows.CurrentProcess())
	}
	if err != nil {
		_ = windows.CloseHandle(job)
		return err
	}
	keeperJob = job
	return nil
}
