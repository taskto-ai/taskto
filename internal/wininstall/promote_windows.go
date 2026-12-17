package wininstall

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/winsec"
)

var ownedAncestors = checkOwnedAncestors

func updateSelf(ctx context.Context, p *winsec.Programs, s managedService, installed, replacement string, admin *windows.SID) error {
	path, err := os.Executable()
	if err != nil || !strings.EqualFold(filepath.Ext(path), ".exe") {
		return ErrState
	}
	if ownedAncestors(filepath.Dir(path), admin) != nil {
		return ErrConflict
	}
	f, err := winsec.OpenOwned(filepath.Dir(path), filepath.Base(path), admin)
	if err != nil {
		return ErrState
	}
	defer f.Close()
	return promote(ctx, p, s, installed, replacement, f)
}

func promote(ctx context.Context, p *winsec.Programs, s managedService, installed, replacement string, source io.Reader) error {
	if err := checkVersion(installed, replacement); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	current, err := p.Open(live)
	if err != nil {
		return err
	}
	if err := p.Stage(next, source); err != nil {
		_ = current.Close()
		return err
	}
	defer func() { _ = p.Remove(next) }()
	if err := p.Stage(backup, current); err != nil {
		_ = current.Close()
		return err
	}
	if err := current.Close(); err != nil {
		return err
	}
	preserve := false
	defer func() {
		if !preserve {
			_ = p.Remove(backup)
		}
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	restore := context.WithoutCancel(ctx)
	if err := switchService(ctx, s, false); err != nil {
		return errors.Join(ErrUpdate, err, switchService(restore, s, true))
	}
	if err := p.Activate(next); err != nil {
		return errors.Join(ErrUpdate, err, switchService(restore, s, true))
	}
	if err := switchService(ctx, s, true); err == nil {
		return nil
	}
	preserve = true
	if switchService(restore, s, false) != nil || p.Activate(backup) != nil || switchService(restore, s, true) != nil {
		return ErrRestore
	}
	return ErrUpdate
}

func staged(p *winsec.Programs, name string) (bool, error) {
	f, err := p.Open(name)
	if f != nil {
		_ = f.Close()
	}
	if absent(err) {
		return false, nil
	}
	return err == nil, err
}

func recoverStaged(ctx context.Context, p *winsec.Programs, s managedService) error {
	hasNew, err := staged(p, next)
	if err != nil {
		return err
	}
	hasOld, err := staged(p, backup)
	if err != nil {
		return err
	}
	if !hasNew && !hasOld {
		return nil
	}
	if err := switchService(ctx, s, true); err != nil {
		if hasNew || !hasOld {
			return err
		}
		return restoreBackup(ctx, p, s)
	}
	for _, name := range []string{next, backup} {
		if err := p.Remove(name); err != nil {
			return err
		}
	}
	return nil
}

func restoreBackup(ctx context.Context, p *winsec.Programs, s managedService) error {
	restore := context.WithoutCancel(ctx)
	if switchService(restore, s, false) != nil {
		return ErrRestore
	}
	old, err := p.Open(backup)
	if err != nil {
		return ErrRestore
	}
	err = p.Stage(next, old)
	_ = old.Close()
	if err != nil || p.Activate(next) != nil || switchService(restore, s, true) != nil {
		return ErrRestore
	}
	return p.Remove(backup)
}

func knownVersion(verify func() (string, error), replacement string) (string, error) {
	installed, err := verify()
	if err != nil {
		return "", ErrState
	}
	if installed != "" {
		return installed, nil
	}
	if _, err := release(replacement); err != nil {
		return "", err
	}
	return replacement, nil
}

func prepareUpdate(ctx context.Context, p *winsec.Programs, s managedService, verify func() (string, error), replacement string) (string, error) {
	if err := recoverStaged(ctx, p, s); err != nil {
		return "", err
	}
	return knownVersion(verify, replacement)
}
