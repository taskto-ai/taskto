//go:build unix

package nodejobs

import (
	"io"
	"os/exec"
	"syscall"
	"time"
)

type group struct {
	cmd *exec.Cmd
}

func startCommand(spec Spec, out io.Writer) (process, error) {
	cmd := exec.Command("/bin/sh", "-c", spec.Command)
	cmd.Dir = spec.Dir
	cmd.Env = spec.Env
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &group{cmd: cmd}, nil
}

func (g *group) Wait() (int, bool) {
	_ = g.cmd.Wait()
	if g.cmd.ProcessState == nil {
		return 0, false
	}
	code := g.cmd.ProcessState.ExitCode()
	return code, code >= 0
}

func (g *group) signal(sig syscall.Signal) { _ = syscall.Kill(-g.cmd.Process.Pid, sig) }

func (g *group) Terminate() { g.signal(syscall.SIGTERM) }

func (g *group) Kill() { g.signal(syscall.SIGKILL) }

func (g *group) Cleanup() { g.signal(syscall.SIGKILL) }
