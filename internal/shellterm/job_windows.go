package shellterm

import (
	"errors"
	"log/slog"
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/winproc"
)

const (
	jobPrefix   = `Global\taskto-terminal-`
	jobQuery    = 0x0004
	jobEnd      = 0x0008
	jobRights   = windows.SYNCHRONIZE | jobQuery | jobEnd
	jobSharing  = "0x10000c"
	hangupGrace = time.Second
	killWait    = 5 * time.Second

	securityAttributesSize = unsafe.Sizeof(windows.SecurityAttributes{})
)

var (
	errSurvivors = errors.New("shellterm: a terminal's programs could not all be ended")
	errJobTaken  = errors.New("shellterm: the job's name is taken")

	kernel32        = windows.NewLazySystemDLL("kernel32.dll")
	createJobObject = kernel32.NewProc("CreateJobObjectW")
	openJobObject   = kernel32.NewProc("OpenJobObjectW")
)

func newJob(id string, owner *windows.SID) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(jobPrefix + id)
	if err != nil {
		return 0, err
	}
	sa, err := ownerOnly(owner, jobSharing)
	if err != nil {
		return 0, err
	}
	made, _, err := createJobObject.Call(uintptr(unsafe.Pointer(sa)), uintptr(unsafe.Pointer(name)))
	if made == 0 {
		return 0, err
	}
	job := windows.Handle(made)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		_ = windows.CloseHandle(job)
		return 0, errJobTaken
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if err := winproc.SetJobInformation(job, windows.JobObjectExtendedLimitInformation, unsafe.Pointer(&info), unsafe.Sizeof(info)); err != nil {
		_ = windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

func openJob(id string) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(jobPrefix + id)
	if err != nil {
		return 0, err
	}
	job, _, err := openJobObject.Call(jobRights, 0, uintptr(unsafe.Pointer(name)))
	if job == 0 {
		return 0, err
	}
	return windows.Handle(job), nil
}

func killJob(job windows.Handle) error {
	if windows.TerminateJobObject(job, 1) != nil || winproc.WaitEmpty(job, time.Now().Add(killWait)) != nil {
		return errSurvivors
	}
	return nil
}

func (c Config) begin(id string) error { return c.keep(id, struct{}{}) }

func sweepRecord(_ *os.Root, id string) error {
	job, err := openJob(id)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(job) }()
	slog.Warn("shellterm: ending a terminal an earlier run left")
	return killJob(job)
}

func liveRecord(_ *os.Root, id string) bool {
	job, err := openJob(id)
	if err != nil {
		return !errors.Is(err, windows.ERROR_FILE_NOT_FOUND)
	}
	_ = windows.CloseHandle(job)
	return true
}
