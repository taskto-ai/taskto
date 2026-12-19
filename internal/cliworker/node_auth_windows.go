package cliworker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/winproc"
)

type sendOnly struct{ io.Writer }

func (sendOnly) Close() error { return nil }

func (d *windowsWork) slotPath(cli CLI, slot Slot) string {
	return filepath.Join(d.State, "cli", string(cli)+string(slot))
}

func (d *windowsWork) slotExists(cli CLI, slot Slot) (bool, error) {
	err := d.policy.CheckDir(d.slotPath(cli, slot))
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
		return false, nil
	}
	return err == nil, err
}

func (d *windowsWork) removeSlot(cli CLI, slot Slot) (bool, error) {
	exists, err := d.slotExists(cli, slot)
	if err != nil || !exists {
		return false, err
	}
	path := d.slotPath(cli, slot)
	root, err := os.OpenRoot(path)
	if err != nil {
		return false, err
	}
	failed := emptyRoot(root, credentials(cli))
	_ = root.Close()
	if failed == nil {
		failed = d.policy.RemoveWork(path, true)
	}
	return true, failed
}

func (d *windowsWork) credentialsExist(cli CLI, slot Slot) (bool, error) {
	exists, err := d.slotExists(cli, slot)
	if err != nil || !exists {
		return false, err
	}
	root, err := os.OpenRoot(d.slotPath(cli, slot))
	if err != nil {
		return false, err
	}
	defer root.Close()
	info, err := root.Lstat(credentials(cli))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.Mode().IsRegular() && info.Size() > 0, nil
}

func emptyRoot(root *os.Root, credentialsName string) error {
	var failed error
	if err := root.Remove(credentialsName); err != nil && !errors.Is(err, fs.ErrNotExist) {
		failed = err
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return errors.Join(failed, err)
	}
	for _, entry := range entries {
		failed = errors.Join(failed, removeEntry(root, entry.Name(), credentialsName))
	}
	return failed
}

func removeEntry(root *os.Root, name, credentialsName string) error {
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode().Type() == fs.ModeDir {
		inner, err := root.OpenRoot(name)
		if err != nil {
			return err
		}
		failed := emptyRoot(inner, credentialsName)
		_ = inner.Close()
		if failed != nil {
			return failed
		}
	}
	return root.Remove(name)
}

func (d *windowsWork) helper(ctx context.Context, w *Worker, req helperRequest, streams helperStreams) error {
	if !req.CLI.OnComputer() || !req.Slot.Valid() || req.Slot.Shared() {
		return ErrUnavailable
	}
	switch req.Op {
	case "exec":
		return d.exec(ctx, w, req, streams)
	case "slot":
		exists, err := d.slotExists(req.CLI, req.Slot)
		if err != nil {
			return err
		}
		return json.NewEncoder(streams.stdout).Encode(map[string]bool{"exists": exists})
	case "reset":
		removed, err := d.removeSlot(req.CLI, req.Slot)
		if err != nil {
			return err
		}
		return json.NewEncoder(streams.stdout).Encode(map[string]bool{"removed": removed})
	case "authfile":
		exists, err := d.credentialsExist(req.CLI, req.Slot)
		if err != nil {
			return err
		}
		return json.NewEncoder(streams.stdout).Encode(map[string]bool{"exists": exists})
	}
	return ErrUnavailable
}

func (d *windowsWork) exec(ctx context.Context, w *Worker, req helperRequest, streams helperStreams) error {
	bin := w.bin(req.CLI)
	if bin == "" || req.Bin != bin {
		return ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, streams.timeout)
	defer cancel()
	c, err := d.cliCommand(req.CLI, req.Slot, bin, req.Args)
	if err != nil {
		return err
	}
	defer func() { _ = d.policy.RemoveWork(c.Temp, true) }()
	err = c.Exchange(ctx, func(_ context.Context, send io.Writer, receive io.Reader) error {
		if streams.stdin != nil {
			_, _ = io.Copy(send, streams.stdin)
		}
		if closer, ok := send.(io.Closer); ok {
			_ = closer.Close()
		}
		_, err := io.Copy(streams.stdout, receive)
		return err
	})
	if errors.Is(err, winproc.ErrCleanup) {
		d.Abort()
		w.Revoke()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func (d *windowsWork) cliCommand(cli CLI, slot Slot, bin string, args []string) (winproc.Command, error) {
	dir, err := d.directory("signin")
	if err != nil {
		return winproc.Command{}, err
	}
	return d.slotCommand(cli, slot, bin, dir, slices.Clone(args))
}

func (d *windowsWork) login(ctx context.Context, w *Worker, l *Login, bin string) {
	defer close(l.done)
	defer l.cancel()
	defer func() {
		select {
		case <-l.ready:
		default:
			close(l.ready)
		}
	}()
	if d.Record("login-start") != nil {
		l.finish(LoginFailed, "the worker could not start the sign-in")
		return
	}
	c, err := d.cliCommand(l.cli, l.slot, bin, loginCommand(l.cli))
	if err != nil {
		_ = d.Record("login-failed")
		l.finish(LoginFailed, "the worker could not start the sign-in")
		return
	}
	defer func() { _ = d.policy.RemoveWork(c.Temp, true) }()
	err = c.ExchangeCombined(ctx, func(_ context.Context, send io.Writer, receive io.Reader) error {
		l.mu.Lock()
		l.stdin = sendOnly{send}
		l.mu.Unlock()
		drainOutput(receive, l.output)
		return nil
	})
	l.mu.Lock()
	l.stdin = nil
	l.mu.Unlock()
	switch {
	case errors.Is(err, winproc.ErrCleanup):
		d.Abort()
		w.Revoke()
		_ = d.Record("login-failed")
		l.finish(LoginFailed, "the CLI's sign-in failed")
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		_ = d.Record("login-stopped")
		l.finish(LoginExpired, "the sign-in wasn't finished in time: start again")
	case ctx.Err() != nil:
		_ = d.Record("login-stopped")
		l.finish(LoginCancelled, "")
	case err != nil:
		_ = d.Record("login-failed")
		l.finish(LoginFailed, l.lastWords(true))
	default:
		w.confirmLogin(ctx, l)
		if l.Info().State == LoginConnected {
			_ = d.Record("login-finished")
		} else {
			_ = d.Record("login-failed")
		}
	}
}

func drainOutput(r io.Reader, out func([]byte)) {
	buf := make([]byte, 4096)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			out(buf[:n])
		}
		if err != nil {
			return
		}
	}
}
