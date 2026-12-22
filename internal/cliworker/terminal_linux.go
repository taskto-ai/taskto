package cliworker

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

func terminalFD(f *os.File, op func(int) error) error {
	raw, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var result error
	if err := raw.Control(func(fd uintptr) { result = op(int(fd)) }); err != nil {
		return err
	}
	return result
}

func resizeTerminal(master *os.File, size TerminalSize) error {
	return terminalFD(master, func(fd int) error {
		return unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &unix.Winsize{Col: size.Cols, Row: size.Rows})
	})
}

func sizeOfTerminal(master *os.File) (TerminalSize, error) {
	var size TerminalSize
	err := terminalFD(master, func(fd int) error {
		ws, err := unix.IoctlGetWinsize(fd, unix.TIOCGWINSZ)
		if err != nil {
			return err
		}
		size = TerminalSize{Cols: ws.Col, Rows: ws.Row}
		return nil
	})
	return size, err
}

func terminalPeer(master *os.File, uid int) (*os.File, error) {
	var peer *os.File
	err := terminalFD(master, func(fd int) error {
		if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
			return err
		}
		slave, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), unix.TIOCGPTPEER, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC)
		if errno != 0 {
			return errno
		}
		peer = os.NewFile(slave, "terminal")
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := peer.Chmod(0o600); err != nil {
		peer.Close()
		return nil, err
	}
	if err := peer.Chown(uid, uid); err != nil {
		peer.Close()
		return nil, err
	}
	return peer, nil
}

func (w *Worker) startTerminal(ctx context.Context, acct account, size TerminalSize) (terminalProcess, error) {
	var p terminalProcess
	uid, err := w.nextTerminalUID()
	if err != nil {
		return p, err
	}
	if err := ctx.Err(); err != nil {
		return p, err
	}
	home, err := os.MkdirTemp(w.cfg.Layout.Root, terminalPrefix)
	if err != nil {
		return p, err
	}
	clean := func() { w.cleanTerminal(uid, home) }
	defer func() {
		if p.master == nil {
			clean()
		}
	}()
	if err := os.Lchown(home, uid, uid); err != nil {
		return p, err
	}
	cmd := w.helperProcess()
	cmd.Args = append(cmd.Args, "terminal", strconv.Itoa(uid), home)
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	if err := setHomeCredential(cmd, acct.home, uid); err != nil {
		return p, err
	}
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		return p, err
	}
	defer func() {
		if p.master == nil {
			master.Close()
		}
	}()
	if err := resizeTerminal(master, size); err != nil {
		return p, err
	}
	peer, err := terminalPeer(master, uid)
	if err != nil {
		return p, err
	}
	defer peer.Close()
	parent, child, err := socketPair()
	if err != nil {
		return p, err
	}
	control, err := net.FileConn(parent)
	parent.Close()
	if err != nil {
		child.Close()
		return p, err
	}
	cmd.Stdin, cmd.Stdout, cmd.ExtraFiles = child, child, []*os.File{peer}
	err = cmd.Start()
	child.Close()
	if err != nil {
		control.Close()
		return p, err
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	stop := func() {
		control.Close()
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			<-exited
		}
	}
	interrupt := context.AfterFunc(ctx, func() { control.Close() })
	defer interrupt()
	if err := control.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		stop()
		return p, err
	}
	var ready [1]byte
	_, err = io.ReadFull(control, ready[:])
	if err != nil || ready[0] != 1 || ctx.Err() != nil {
		stop()
		return p, errors.New("terminal helper did not start")
	}
	p = terminalProcess{master: master, stop: func() { stop(); clean() }, exited: exited}
	return p, nil
}

func runTerminal(uid int, home string, stdin *os.File, stdout io.Writer) error {
	if uid < minUIDBase+maxHome || uid > maxUID || os.Getuid() != uid || os.Geteuid() != uid || os.Getgid() != uid || os.Getegid() != uid {
		return ErrTerminalDisabled
	}
	if err := unprivileged(helperRequest{}); err != nil {
		return err
	}
	if err := unix.Setrlimit(unix.RLIMIT_NPROC, &unix.Rlimit{Cur: terminalProcessLimit, Max: terminalProcessLimit}); err != nil {
		return err
	}
	if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
		return err
	}
	setUmask(0o077)
	peer := os.NewFile(3, "terminal")
	unix.CloseOnExec(3)
	cmd := exec.CommandContext(context.Background(), "/bin/bash", "--noprofile", "--norc", "--login", "-i")
	cmd.Dir = home
	cmd.Env = []string{
		"PATH=/usr/bin:/bin", "HOME=" + home, "TMPDIR=" + home, "HISTFILE=/dev/null",
		"LANG=C.UTF-8", "TERM=xterm-256color", "SHELL=/bin/bash",
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = peer, peer, peer
	newSession(cmd)
	cmd.SysProcAttr.Setctty = true
	done := make(chan struct{})
	defer close(done)
	err := startRestrictedShell(cmd, home, done)
	peer.Close()
	if err != nil {
		return err
	}
	stopped := make(chan struct{})
	go func() {
		_, _ = stdin.Read(make([]byte, 1))
		close(stopped)
	}()
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	if _, err := stdout.Write([]byte{1}); err == nil {
		select {
		case <-stopped:
		case <-exited:
		}
	}
	_ = cmd.Process.Kill()
	<-exited
	return reapTerminalJobs()
}

func reapTerminalJobs() error {
	for {
		if err := unix.Kill(-1, unix.SIGKILL); err != nil && !errors.Is(err, unix.ESRCH) && !errors.Is(err, unix.EPERM) {
			return err
		}
		pid, err := unix.Wait4(-1, nil, unix.WNOHANG, nil)
		if errors.Is(err, unix.ECHILD) {
			return nil
		}
		if errors.Is(err, unix.EINTR) || pid > 0 {
			continue
		}
		if err != nil {
			return err
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (w *Worker) nextTerminalUID() (int, error) {
	iso := w.cfg.Isolation
	if w.cfg.AdoptLegacy {
		return 0, ErrTerminalDisabled
	}
	if err := w.checkLegacyOwners(iso.UIDBase + firstHome); err != nil {
		return 0, err
	}
	uid, err := w.reserveTerminalUID()
	if err != nil {
		return 0, err
	}
	taken, err := iso.accountIDs()
	if err != nil {
		return 0, err
	}
	if taken[uid] {
		return 0, ErrTerminalDisabled
	}
	pids, err := uidProcesses(uid)
	if err != nil || len(pids) != 0 {
		return 0, ErrTerminalDisabled
	}
	return uid, nil
}

func (w *Worker) reserveTerminalUID() (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	uid := w.cfg.Isolation.UIDBase + maxHome + w.terminalSerial
	if uid > maxUID {
		return 0, ErrTerminalDisabled
	}
	w.terminalSerial++
	return uid, nil
}

func (w *Worker) cleanTerminal(uid int, home string) {
	if err := killUID(uid, uidWait, w.killAllAs); err != nil {
		slog.Error("cliworker: terminal jobs could not be stopped")
		if w.cfg.terminalFailure != nil {
			w.cfg.terminalFailure()
		}
		return
	}
	if err := removeTree(home, true); err != nil {
		slog.Warn("cliworker: could not clean up a terminal directory")
	}
}
