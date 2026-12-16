//go:build unix

package cliworker

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

const supported = true

func newGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	dieWithParent(cmd.SysProcAttr)
}

func signalGroup(pgid int, sig syscall.Signal) error {
	if pgid <= 1 {
		return errors.New("refusing to signal an invalid process group")
	}
	err := syscall.Kill(-pgid, sig)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

func groupExists(pgid int) bool {
	return !errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH)
}

const (
	sigTerm = syscall.SIGTERM
	sigKill = syscall.SIGKILL
)

func execve(bin string, argv, env []string) error {
	return syscall.Exec(bin, argv, env)
}

func closeStdin() error { return closeFd(0) }

func closeFd(fd int) error {
	f, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	return dup2(int(f.Fd()), fd)
}

func newSession(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	dieWithParent(cmd.SysProcAttr)
}

func leadSession(cmd *exec.Cmd) {
	cmd.SysProcAttr.Setpgid = false
	cmd.SysProcAttr.Setsid = true
}

func socketPair() (parent, child *os.File, err error) {
	syscall.ForkLock.RLock()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err == nil {
		syscall.CloseOnExec(fds[0])
		syscall.CloseOnExec(fds[1])
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, nil, err
	}
	return os.NewFile(uintptr(fds[0]), "route-parent"), os.NewFile(uintptr(fds[1]), "route-child"), nil
}

func setUmask(mask int) { syscall.Umask(mask) }

func ownedBy(path string, uid int, socket bool) bool {
	info, err := os.Lstat(path)
	if err != nil {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != uid {
		return false
	}
	if socket {
		return info.Mode()&os.ModeSocket != 0
	}
	return info.IsDir() && info.Mode().Perm()&0o022 == 0
}

func startProcess(cmd *exec.Cmd) error { return cmd.Start() }

func chdirHeld() error {
	f := os.NewFile(uintptr(workFD), "work")
	defer f.Close()
	return f.Chdir()
}
