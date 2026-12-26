//go:build unix

package main

import (
	"os"
	"os/exec"
	"syscall"
	"time"

	"taskto.ai/taskto/internal/ptyio"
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
	return launched{ended: ended, end: func() { endProcess(cmd.Process, ended) }}, nil
}

func endProcess(process *os.Process, ended <-chan struct{}) {
	for _, sent := range []os.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		_ = process.Signal(sent)
		select {
		case <-ended:
			return
		case <-time.After(clientStopWait + windowStopWait):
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
