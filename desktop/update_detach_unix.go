//go:build unix

package main

import (
	"os/exec"
	"syscall"
	"time"

	"taskto.ai/taskto/internal/ptyio"
)

const groupLook = 50 * time.Millisecond

var (
	fullDisk    = []error{syscall.EDQUOT}
	notPrograms = []error{syscall.ENOEXEC}
)

func launchDetached(cmd *exec.Cmd) (launched, error) {
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return launched{}, err
	}
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_ = cmd.Wait()
	}()
	return launched{ended: ended, end: func() { endGroup(cmd.Process.Pid) }}, nil
}

func endGroup(leader int) {
	for _, sent := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		if syscall.Kill(-leader, sent) != nil {
			return
		}
		for until := time.Now().Add(clientStopWait + windowStopWait); time.Now().Before(until); time.Sleep(groupLook) {
			if syscall.Kill(-leader, 0) != nil {
				return
			}
		}
	}
}

func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

func startDetached(cmd *exec.Cmd) error {
	if err := ptyio.CloseInheritedOnExec(); err != nil {
		return err
	}
	return cmd.Start()
}
