//go:build unix

package cliworker

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
)

func (s NodeSignIn) SignedIn(ctx context.Context) (bool, error) {
	if err := s.Check(); err != nil {
		return false, err
	}
	home, err := storedHome(s.State)
	if errors.Is(err, ErrConnectFirst) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	dirs := nodeLayout(s.State).Home(home)
	config := dirs.ConfigOf(s.CLI, s.slot())
	if _, err := os.Lstat(config); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if s.CLI == Grok {
		info, err := os.Stat(filepath.Join(config, credentials(s.CLI)))
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return err == nil && info.Mode().IsRegular() && info.Size() > 0, err
	}
	out, errOut, err := s.ask(ctx, dirs)
	st, err := readStatus(s.CLI, out, errOut, err)
	return st.LoggedIn, err
}

func (s NodeSignIn) ask(ctx context.Context, dirs Dirs) ([]byte, []byte, error) {
	var out, errOut bytes.Buffer
	cmd := exec.CommandContext(ctx, s.Bin, statusCommand(s.CLI)...)
	cmd.Dir, cmd.Env = dirs.Home, env(s.CLI, s.slot(), dirs, s.Path, Overrides{}, nil, nil, Ask)
	cmd.Stdout, cmd.Stderr = &limitedWriter{w: &out, n: 64 << 10}, &limitedWriter{w: &errOut, n: 4 << 10}
	cmd.WaitDelay = time.Second
	newGroup(cmd)
	cmd.Cancel = func() error { return signalGroup(cmd.Process.Pid, syscall.SIGKILL) }
	ended := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		if err := noNewPrivs(); err != nil {
			ended <- err
			return
		}
		ended <- cmd.Run()
	}()
	err := <-ended
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return out.Bytes(), errOut.Bytes(), err
}
