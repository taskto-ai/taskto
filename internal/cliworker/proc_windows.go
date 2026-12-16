package cliworker

import (
	"errors"
	"os"
	"os/exec"
	"sync"
	"syscall"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/winproc"
)

type signal int

const (
	sigTerm signal = 15
	sigKill signal = 9
)

const cliActiveProcesses = 2048

var (
	jobsMu        sync.Mutex
	jobs          = map[int]*winproc.Job{}
	pendingLimits = map[*exec.Cmd]winproc.Limits{}
)

func newGroup(cmd *exec.Cmd) {
	winproc.Prepare(cmd, 0)
	setLimits(cmd, winproc.Limits{UI: winproc.CLIUILimits, ActiveProcesses: cliActiveProcesses})
}

func newSession(cmd *exec.Cmd) {
	winproc.Prepare(cmd, 0)
	setLimits(cmd, winproc.Limits{})
}

func leadSession(*exec.Cmd) {}

func setLimits(cmd *exec.Cmd, l winproc.Limits) {
	jobsMu.Lock()
	pendingLimits[cmd] = l
	jobsMu.Unlock()
}

func startProcess(cmd *exec.Cmd) error {
	jobsMu.Lock()
	limits, ok := pendingLimits[cmd]
	delete(pendingLimits, cmd)
	jobsMu.Unlock()
	if !ok {
		return cmd.Start()
	}
	job, err := winproc.NewJob(limits)
	if err != nil {
		return err
	}
	if err := winproc.Start(cmd, job); err != nil {
		_ = job.Close()
		return err
	}
	pid := cmd.Process.Pid
	jobsMu.Lock()
	jobs[pid] = job
	jobsMu.Unlock()
	go func() {
		winproc.Wait(pid)
		dropJob(pid)
	}()
	return nil
}

func dropJob(pid int) {
	jobsMu.Lock()
	job := jobs[pid]
	delete(jobs, pid)
	jobsMu.Unlock()
	_ = job.Close()
}

func signalGroup(pgid int, sig signal) error {
	if pgid <= 1 {
		return errors.New("refusing to signal an invalid process group")
	}
	if sig == sigTerm {
		_ = winproc.Interrupt(pgid)
		return nil
	}
	jobsMu.Lock()
	job := jobs[pgid]
	delete(jobs, pgid)
	jobsMu.Unlock()
	if job != nil {
		err := job.Terminate()
		_ = job.Close()
		return err
	}
	_ = winproc.TerminateProcess(pgid)
	return nil
}

func startTime(pid int) (string, error) { return winproc.StartTime(pid) }

func waitLeader(pid int) bool { return winproc.Wait(pid) }

func groupExists(pgid int) bool { return winproc.Running(pgid) }

func groupLive(pgid int) bool { return pgid > 1 && winproc.Running(pgid) }

func bootID() string { return winproc.Instance() }

func execve(bin string, argv, env []string) error {
	if err := winproc.CheckProgramName(bin); err != nil {
		return err
	}
	return runProgram(bin, argv, env)
}

func runProgram(bin string, argv, env []string) error {
	token, err := winproc.RestrictedToken()
	if err != nil {
		return err
	}
	defer token.Close()
	cmd := &exec.Cmd{Path: bin, Args: argv, Env: env, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}
	winproc.Prepare(cmd, token)
	cmd.SysProcAttr.CreationFlags &^= windows.CREATE_SUSPENDED | windows.CREATE_NEW_PROCESS_GROUP
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			os.Exit(exit.ExitCode())
		}
		return err
	}
	os.Exit(0)
	return nil
}

func closeStdin() error { return closeFd(0) }

func closeFd(fd int) error {
	nul, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	handle := syscall.Handle(nul.Fd())
	switch fd {
	case 0:
		os.Stdin = nul
		return windows.SetStdHandle(windows.STD_INPUT_HANDLE, windows.Handle(handle))
	case 1:
		os.Stdout = nul
		return windows.SetStdHandle(windows.STD_OUTPUT_HANDLE, windows.Handle(handle))
	case 2:
		os.Stderr = nul
		return windows.SetStdHandle(windows.STD_ERROR_HANDLE, windows.Handle(handle))
	}
	_ = nul.Close()
	return errUnsupported
}
