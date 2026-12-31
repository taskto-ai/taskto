//go:build linux || darwin

package shellterm

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"

	"taskto.ai/taskto/internal/ptyio"
)

const (
	controlFD = 3 + iota
	ttyFD
	folderFD

	maxLine = 64 << 10
)

const (
	refusedRoot   = "root"
	refusedFolder = "folder"
	refusedStart  = "start"
)

const (
	exitEnded     = 0
	exitRefused   = 2
	exitSurvivors = 3
	exitStopped   = 4

	shellUmask = 0o022
)

type request struct {
	Program string   `json:"program"`
	Argv    []string `json:"argv"`
	Env     []string `json:"env"`
}

type answer struct {
	Refused string `json:"refused,omitempty"`
	Shell   int    `json:"shell,omitempty"`
	Start   string `json:"start,omitempty"`
	Cgroup  string `json:"cgroup,omitempty"`
}

func refuseRoot(uid, euid int) error {
	if uid == 0 || euid == 0 {
		return ErrRoot
	}
	return nil
}

func readLine(r io.Reader, v any) error {
	line, err := bufio.NewReader(io.LimitReader(r, maxLine)).ReadBytes('\n')
	if err != nil {
		return err
	}
	return json.Unmarshal(line, v)
}

func RunHelper() int {
	runtime.LockOSThread()
	control := os.NewFile(controlFD, "control")
	say := json.NewEncoder(control).Encode
	if err := prepare(); err != nil {
		refused := refusedStart
		if errors.Is(err, ErrRoot) {
			refused = refusedRoot
		}
		_ = say(answer{Refused: refused})
		return exitRefused
	}
	stops := make(chan os.Signal, 1)
	signal.Notify(stops, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	if say(answer{Cgroup: ownCgroup()}) != nil {
		return exitRefused
	}
	var req request
	if readLine(control, &req) != nil {
		return exitRefused
	}
	if err := enterFolder(os.NewFile(folderFD, "folder")); err != nil {
		_ = say(answer{Refused: refusedFolder})
		return exitRefused
	}
	tty := os.NewFile(ttyFD, "terminal")
	shell, err := startShell(req, tty)
	if err != nil {
		_ = say(answer{Refused: refusedStart})
		return exitRefused
	}
	release := holdOutput(tty)
	defer release()
	_ = os.Chdir("/")
	exited := make(chan struct{})
	tree := newTree(shell, startOf(shell), os.Getpid())
	go reapUntil(shell, exited)
	closed := make(chan struct{})
	if say(answer{Shell: shell, Start: tree.start}) != nil {
		close(closed)
	} else {
		go func() {
			_, _ = control.Read(make([]byte, 1))
			close(closed)
		}()
	}
	code := exitEnded
	select {
	case <-exited:
	case <-closed:
		release()
	case <-stops:
		release()
		code = exitStopped
	}
	tree.hangUp()
	if tree.kill() != nil {
		return exitSurvivors
	}
	return code
}

func prepare() error {
	if err := refuseRoot(os.Getuid(), os.Geteuid()); err != nil {
		return err
	}
	if err := ptyio.CloseInheritedOnExec(); err != nil {
		return err
	}
	syscall.Umask(shellUmask)
	return confine()
}

func enterFolder(dir *os.File) error {
	defer func() { _ = dir.Close() }()
	held, err := dir.Stat()
	if err != nil {
		return err
	}
	if err := dir.Chdir(); err != nil {
		return err
	}
	path, err := syscall.Getwd()
	if err != nil || !filepath.IsAbs(path) {
		return ErrFolderGone
	}
	named, err := os.Stat(path)
	if err != nil || !os.SameFile(held, named) {
		return ErrFolderGone
	}
	return nil
}

func startShell(req request, tty *os.File) (int, error) {
	cmd := &exec.Cmd{
		Path: req.Program, Args: req.Argv, Env: req.Env,
		Stdin: tty, Stdout: tty, Stderr: tty,
		SysProcAttr: &syscall.SysProcAttr{Setsid: true, Setctty: true},
	}
	dieWithParent(cmd.SysProcAttr)
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	return cmd.Process.Pid, nil
}

func reapUntil(shell int, exited chan<- struct{}) {
	for {
		pid, err := syscall.Wait4(-1, nil, 0, nil)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if pid == shell || err != nil && shell != 0 {
			close(exited)
			shell = 0
		}
		if err != nil {
			return
		}
	}
}
