package cliworker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func (w *Worker) removeAccount(ctx context.Context, acct account) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if b := w.browserStopper(); b != nil {
		if err := b.StopAll(ctx, acct.public()); err != nil {
			return fmt.Errorf("stopping the account's browsers: %w", err)
		}
	}
	if err := w.quiesce(ctx, scope{id: acct.id, all: true}); err != nil {
		return err
	}
	if iso := w.cfg.Isolation; iso != nil {
		uid, err := iso.uidOf(acct.home)
		if err != nil {
			return err
		}
		if err := killUID(uid, uidWait, w.killAllAs); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	w.dropUnixUser(acct.home)
	name := "h" + strconv.FormatInt(acct.home, 10)
	trash, err := w.detach(w.cfg.Layout.Home(acct.home).Root, name)
	if err != nil {
		return fmt.Errorf("taking the account's directory away: %w", err)
	}
	w.dropState(acct.id)
	if trash != "" {
		if err := removeTree(trash, w.cfg.Isolation != nil); err != nil {
			return fmt.Errorf("removing the account's old directory: %w", err)
		}
	}
	return w.removeLeft(name)
}

func (w *Worker) removeLeft(name string) error {
	for _, where := range []struct{ dir, prefix string }{
		{w.cfg.Layout.Root, detachedPrefix + name + "-"},
		{w.trashDir(), name + "-"},
	} {
		left, err := entriesWithPrefix(where.dir, where.prefix)
		if err != nil {
			return fmt.Errorf("looking for what an earlier removal left: %w", err)
		}
		for _, p := range left {
			if err := removeTree(p, w.cfg.Isolation != nil); err != nil {
				return fmt.Errorf("removing what an earlier removal left: %w", err)
			}
		}
	}
	return nil
}

func entriesWithPrefix(dir, prefix string) ([]string, error) {
	return entriesMatching(dir, func(name string) bool { return strings.HasPrefix(name, prefix) })
}

func entriesWithSuffix(dir, suffix string) ([]string, error) {
	return entriesMatching(dir, func(name string) bool { return strings.HasSuffix(name, suffix) })
}

func entriesMatching(dir string, match func(name string) bool) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if match(e.Name()) {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out, nil
}

const uidWait = 5 * time.Second

func (w *Worker) dropState(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for k := range w.logins {
		if k.id == id {
			delete(w.logins, k)
		}
	}
	for tid, t := range w.turns {
		if t.acct.id == id {
			delete(w.turns, tid)
		}
	}
}

func (w *Worker) trashDir() string { return filepath.Join(w.stateDir(), "trash") }

func (w *Worker) detach(root, name string) (string, error) {
	info, err := os.Lstat(root)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(w.trashDir(), 0o700); err != nil {
		return "", err
	}
	var r [8]byte
	if _, err := rand.Read(r[:]); err != nil {
		return "", err
	}
	leaf := name + "-" + hex.EncodeToString(r[:])
	aside := filepath.Join(filepath.Dir(root), detachedPrefix+leaf)
	if err := os.Rename(root, aside); err != nil {
		return "", err
	}
	if err := syncDir(filepath.Dir(root)); err != nil {
		return "", err
	}
	if hook := w.detachHookForTest; hook != nil {
		if err := hook(); err != nil {
			return "", err
		}
	}
	if info.IsDir() {
		if err := takeOver(aside, w.cfg.Isolation != nil); err != nil {
			return "", err
		}
	}
	trash := filepath.Join(w.trashDir(), leaf)
	if err := os.Rename(aside, trash); err != nil {
		return "", err
	}
	if err := syncDir(filepath.Dir(root)); err != nil {
		return "", err
	}
	return trash, nil
}

const detachedPrefix = ".detached-"

func (w *Worker) sweepDetached() error {
	left, err := entriesWithPrefix(w.cfg.Layout.Root, detachedPrefix)
	if err != nil {
		return fmt.Errorf("cliworker: looking for what a removal left: %w", err)
	}
	for _, p := range left {
		if err := removeTree(p, w.cfg.Isolation != nil); err != nil {
			return fmt.Errorf("cliworker: removing what a removal left: %w", err)
		}
	}
	return nil
}

func takeOver(path string, chown bool) error {
	if chown {
		if err := os.Lchown(path, os.Getuid(), os.Getgid()); err != nil {
			return err
		}
	}
	return os.Chmod(path, 0o700)
}

func removeTree(path string, chown bool) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return os.Remove(path)
	}
	if err := takeOver(path, chown); err != nil {
		return err
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return err
	}
	err = removeContents(root, chown)
	if closeErr := root.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Remove(path)
}

func removeContents(dir *os.Root, chown bool) error {
	f, err := dir.Open(".")
	if err != nil {
		return err
	}
	entries, err := f.ReadDir(-1)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		info, err := dir.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			if err := dir.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			continue
		}
		if chown {
			if err := dir.Lchown(name, os.Getuid(), os.Getgid()); err != nil {
				return err
			}
		}
		if err := dir.Chmod(name, 0o700); err != nil {
			return err
		}
		sub, err := dir.OpenRoot(name)
		if err != nil {
			return err
		}
		err = removeContents(sub, chown)
		if closeErr := sub.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
		if err := dir.Remove(name); err != nil {
			return err
		}
	}
	return nil
}

func (w *Worker) sweepTrash() error {
	entries, err := os.ReadDir(w.trashDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		if err := removeTree(filepath.Join(w.trashDir(), e.Name()), w.cfg.Isolation != nil); err != nil {
			errs = append(errs, fmt.Errorf("removing %s from the trash: %w", e.Name(), err))
		}
	}
	return errors.Join(errs...)
}

func (w *Worker) removeLegacy(user int64) error {
	name := "u" + strconv.FormatInt(user, 10)
	trash, err := w.detach(w.cfg.Layout.legacy(user), name)
	if err != nil {
		return err
	}
	if trash != "" {
		if err := removeTree(trash, w.cfg.Isolation != nil); err != nil {
			return err
		}
	}
	return w.removeLeft(name)
}

func (w *Worker) legacyDirs() ([]int64, error) {
	entries, err := os.ReadDir(w.cfg.Layout.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []int64
	for _, e := range entries {
		id, ok := strings.CutPrefix(e.Name(), "u")
		if !ok {
			continue
		}
		if n, err := strconv.ParseInt(id, 10, 64); err == nil && n > 0 && strconv.FormatInt(n, 10) == id {
			out = append(out, n)
		}
	}
	return out, nil
}
