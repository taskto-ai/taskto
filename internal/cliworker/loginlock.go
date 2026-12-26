package cliworker

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"taskto.ai/taskto/internal/lockfile"
)

const MaxSignInAccount = 9

var ErrLoginInProgress = errors.New("a sign-in of this account is already in progress on this computer")

var errLoginLockName = errors.New("cli worker: a sign-in needs a known CLI and an account number from 1 to 9")

func numberedSlot(number int) Slot {
	if number == 1 {
		return ""
	}
	return Slot(strconv.Itoa(number))
}

func loginLockName(cli CLI, slot Slot) (string, error) {
	at := slices.Index(Binaries, cli)
	if at < 0 || !cli.Valid() || !slot.Valid() || slot.Shared() {
		return "", errLoginLockName
	}
	number := 1
	if slot != "" {
		var err error
		if number, err = strconv.Atoi(string(slot)); err != nil {
			return "", errLoginLockName
		}
	}
	return string(Binaries[at]) + "-" + strconv.Itoa(number) + ".lock", nil
}

func lockLogin(state string, cli CLI, slot Slot) (func(), error) {
	name, err := loginLockName(cli, slot)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(state, "login-locks", name)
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
	state := w.cfg.LoginState
	if w.node != nil {
		state = w.node.state
	}
	if state == "" {
		return func() {}, nil
	}
	return lockLogin(state, cli, slot)
}

func (l *Login) close() {
	if l.unlock != nil {
		l.unlock()
	}
	close(l.done)
}
