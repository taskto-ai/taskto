//go:build linux || darwin

package shellterm

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"taskto.ai/taskto/internal/ptyio"
)

const (
	startWait  = 5 * time.Second
	termName   = "xterm-256color"
	helperWait = hangupGrace + killWait + 2*time.Second
)

var errNoHelper = errors.New("the terminal's helper did not start")

func (c Config) environment() []string {
	return []string{
		"HOME=" + c.Account.Home,
		"USER=" + c.Account.Name,
		"LOGNAME=" + c.Account.Name,
		"SHELL=" + c.Account.Shell,
		"PATH=" + c.Path,
		"LANG=" + c.Lang,
		"TERM=" + termName,
		"TMPDIR=" + c.TempDir,
	}
}

type tty struct{ *os.File }

func (t tty) resize(size ptyio.Size) error { return ptyio.Resize(t.File, size) }

func (t tty) settle(want ptyio.Size, until, now time.Time) { ptyio.Settle(t.File, want, until, now) }

func ordinaryUser() error { return refuseRoot(os.Getuid(), os.Geteuid()) }

func (c Config) checkSystem() error {
	if !cleanValue(c.Path) || !cleanValue(c.Lang) || !cleanPath(c.TempDir) {
		return errors.New("shellterm: the shell's path, language and temporary folder must be set")
	}
	return nil
}

func (e *Engine) start(ctx context.Context, id string, dir *os.File, command Command, size ptyio.Size) (*process, error) {
	if err := e.guard(); err != nil {
		return nil, err
	}
	if e.cfg.Scope != "" {
		p, err := e.launch(ctx, id, dir, command, size, true)
		if !errors.Is(err, errNoHelper) || ctx.Err() != nil {
			return p, err
		}
		slog.Warn("shellterm: the terminal starts without a control group of its own")
	}
	p, err := e.launch(ctx, id, dir, command, size, false)
	if errors.Is(err, errNoHelper) {
		return nil, ErrStart
	}
	return p, err
}

func (e *Engine) helper(id string, scoped bool) *exec.Cmd {
	if !scoped {
		cmd := exec.CommandContext(context.Background(), e.cfg.Exe, HelperArg)
		cmd.Env = []string{"PATH=" + e.cfg.Path}
		return cmd
	}
	cmd := exec.CommandContext(context.Background(), e.cfg.Scope, "--user", "--scope", "--quiet", "--collect", "--unit="+scopeName(id), "--", e.cfg.Exe, HelperArg)
	cmd.Env = []string{"PATH=" + e.cfg.Path}
	for _, name := range []string{"XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS"} {
		if v, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+v)
		}
	}
	return cmd
}

type launched struct {
	cfg     Config
	id      string
	control *os.File
	cmd     *exec.Cmd
	exited  chan struct{}
	ready   bool
	cgroup  string
	shell   answer
}

func (e *Engine) launch(ctx context.Context, id string, dir *os.File, command Command, size ptyio.Size, scoped bool) (*process, error) {
	master, err := ptyio.OpenMaster()
	if err != nil {
		return nil, ErrStart
	}
	l, err := e.launchOn(ctx, master, id, dir, command, size, scoped)
	if err != nil {
		_ = master.Close()
		return nil, err
	}
	return &process{screen: tty{master}, exited: l.exited, end: l.end}, nil
}

func (e *Engine) launchOn(ctx context.Context, master *os.File, id string, dir *os.File, command Command, size ptyio.Size, scoped bool) (*launched, error) {
	peer, err := ptyio.OpenPeer(master)
	if err != nil {
		return nil, ErrStart
	}
	defer func() { _ = peer.Close() }()
	if err := ptyio.Resize(master, size); err != nil {
		return nil, ErrStart
	}
	control, child, err := controlPair()
	if err != nil {
		return nil, ErrStart
	}
	cmd := e.helper(id, scoped)
	cmd.Dir = "/"
	cmd.ExtraFiles = []*os.File{child, peer, dir}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err = cmd.Start()
	_ = child.Close()
	if err != nil {
		_ = control.Close()
		return nil, errNoHelper
	}
	l := &launched{cfg: e.cfg, id: id, control: control, cmd: cmd, exited: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(l.exited)
	}()
	if err := l.handshake(ctx, e.request(command)); err != nil {
		if !l.ready {
			_ = cmd.Process.Kill()
		}
		l.end()
		return nil, err
	}
	return l, nil
}

func (e *Engine) request(command Command) request {
	if args := command.args(); args != nil {
		return request{Program: e.cfg.Exe, Argv: append([]string{filepath.Base(e.cfg.Exe)}, args...), Env: e.cfg.environment()}
	}
	shell := e.cfg.Account.Shell
	return request{Program: shell, Argv: []string{"-" + filepath.Base(shell)}, Env: e.cfg.environment()}
}

func (l *launched) handshake(ctx context.Context, req request) error {
	if l.control.SetDeadline(time.Now().Add(startWait)) != nil {
		return ErrStart
	}
	defer context.AfterFunc(ctx, func() { _ = l.control.SetDeadline(time.Now()) })()
	var ready answer
	if readLine(l.control, &ready) != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		return errNoHelper
	}
	l.ready = true
	if err := ready.refusal(); err != nil {
		return err
	}
	l.cgroup = ready.Cgroup
	if l.keep() != nil {
		return ErrStart
	}
	if json.NewEncoder(l.control).Encode(req) != nil || readLine(l.control, &l.shell) != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		return ErrStart
	}
	if err := l.shell.refusal(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if l.shell.Shell <= 1 || l.keep() != nil {
		return ErrStart
	}
	return nil
}

func (l *launched) keep() error {
	helper := l.cmd.Process.Pid
	return l.cfg.keep(l.id, record{
		Boot: bootID(), Cgroup: l.cgroup,
		Helper: helper, HelperStart: startOf(helper),
		Shell: l.shell.Shell, ShellStart: l.shell.Start,
	})
}

func (a answer) refusal() error {
	switch a.Refused {
	case "":
		return nil
	case refusedRoot:
		return ErrRoot
	case refusedFolder:
		return ErrFolderGone
	}
	return ErrStart
}

func (l *launched) end() bool {
	_ = l.control.Close()
	select {
	case <-l.exited:
	case <-time.After(helperWait):
		_ = l.cmd.Process.Kill()
		<-l.exited
	}
	code := l.cmd.ProcessState.ExitCode()
	var left error
	switch code {
	case exitEnded, exitRefused, exitStopped:
	case exitSurvivors:
		left = errSurvivors
	default:
		left = newTree(l.shell.Shell, l.shell.Start, 0).kill()
	}
	if err := errors.Join(left, killScope(l.id, l.cgroup)); err != nil {
		slog.Error("shellterm: a terminal's programs could not all be ended")
	} else {
		l.cfg.drop(l.id)
	}
	return code == exitEnded || code == exitSurvivors
}

func controlPair() (parent, child *os.File, err error) {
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
	if err := syscall.SetNonblock(fds[0], true); err != nil {
		_ = syscall.Close(fds[0])
		_ = syscall.Close(fds[1])
		return nil, nil, err
	}
	return os.NewFile(uintptr(fds[0]), "control"), os.NewFile(uintptr(fds[1]), "control"), nil
}
