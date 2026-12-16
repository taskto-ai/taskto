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
