package winproc

import (
	"math"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

var procNtResumeProcess = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess")

const GroupFlags = windows.CREATE_SUSPENDED | windows.CREATE_NEW_PROCESS_GROUP

func Prepare(cmd *exec.Cmd, token windows.Token) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= GroupFlags
	cmd.SysProcAttr.HideWindow = true
	if token != 0 {
		cmd.SysProcAttr.Token = syscall.Token(token)
	}
}

func Start(cmd *exec.Cmd, job *Job) error {
	if cmd.SysProcAttr == nil || cmd.SysProcAttr.CreationFlags&windows.CREATE_SUSPENDED == 0 {
		Prepare(cmd, 0)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	var failure error
	if err := cmd.Process.WithHandle(func(h uintptr) {
		if failure = job.Assign(windows.Handle(h)); failure != nil {
			return
		}
		if r, _, _ := procNtResumeProcess.Call(h); r != 0 {
			failure = windows.NTStatus(uint32(uint64(r) & math.MaxUint32))
		}
	}); err != nil && failure == nil {
		failure = err
	}
	if failure != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return failure
	}
	return nil
}
