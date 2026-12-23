package cliworker

import (
	"errors"
	"os"
	"path/filepath"

	"taskto.ai/taskto/internal/lockfile"
)

var ErrLoginInProgress = errors.New("a sign-in of this account is already in progress on this computer")

func loginLockFile(state string, cli CLI, slot Slot) string {
	name := string(slot)
	if name == "" {
		name = "1"
	}
	return filepath.Join(state, "login-locks", string(cli)+"-"+name+".lock")
}

func lockLogin(state string, cli CLI, slot Slot) (func(), error) {
	path := loginLockFile(state, cli, slot)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := lockfile.Lock(path)
	if errors.Is(err, lockfile.ErrLocked) {
		return nil, ErrLoginInProgress
	}
	if err != nil {
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}

func (w *Worker) lockLogin(cli CLI, slot Slot) (func(), error) {
	if w.node == nil || w.node.state == "" {
		return func() {}, nil
	}
	return lockLogin(w.node.state, cli, slot)
}

func (l *Login) close() {
	if l.unlock != nil {
		l.unlock()
	}
	close(l.done)
}
