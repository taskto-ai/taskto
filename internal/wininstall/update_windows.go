package wininstall

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"taskto.ai/taskto/internal/winsec"
)

var (
	ErrVersion = errors.New("the Windows replacement version is older or unknown")
	ErrUpdate  = errors.New("the Windows update failed")
	ErrRestore = errors.New("the Windows update could not restore the previous version")
)

const (
	live   = "taskto.exe"
	backup = "taskto.exe.old"
	next   = "taskto.exe.new"
)

func release(text string) ([3]uint64, error) {
	var version [3]uint64
	parts := strings.Split(strings.TrimPrefix(text, "v"), ".")
	if len(parts) != len(version) || !strings.HasPrefix(text, "v") {
		return version, ErrVersion
	}
	for i, part := range parts {
		v, err := strconv.ParseUint(part, 10, 64)
		if err != nil || strconv.FormatUint(v, 10) != part {
			return version, ErrVersion
		}
		version[i] = v
	}
	return version, nil
}

func checkVersion(installed, replacement string) error {
	old, err := release(installed)
	if err != nil {
		return err
	}
	newer, err := release(replacement)
	if err != nil {
		return err
	}
	for i, v := range newer {
		if v < old[i] {
			return ErrVersion
		}
		if v > old[i] {
			break
		}
	}
	return nil
}

type managedService interface {
	running(context.Context, bool) error
}

type service struct {
	handle *mgr.Service
}

func (s service) running(ctx context.Context, want bool) error {
	target := svc.Stopped
	if want {
		target = svc.Running
	}
	sent := false
	for ctx.Err() == nil {
		status, err := s.handle.Query()
		if err != nil {
			return err
		}
		if status.State == target {
			return nil
		}
		switch status.State {
		case svc.Running:
			if sent {
				return ErrUpdate
			}
			if _, err := s.handle.Control(svc.Stop); err != nil {
				return err
			}
			sent = true
		case svc.Stopped:
			if sent {
				return ErrUpdate
			}
			if err := s.handle.Start(); err != nil {
				return err
			}
			sent = true
		case svc.StartPending, svc.StopPending:
		default:
			return ErrUpdate
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	return ctx.Err()
}

func switchService(ctx context.Context, s managedService, running bool) error {
	bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return s.running(bounded, running)
}

func Update(ctx context.Context, r Records, verified func(Accounts) (string, error), replacement string) error {
	return Exclusive(func() error {
		if verified == nil {
			return ErrState
		}
		intent, a, err := r.Read()
		if err != nil || intent.Phase != "done" {
			return ErrState
		}
		account, err := GateAccount()
		if err != nil || !intent.Owns(account) {
			return ErrConflict
		}
		installed, err := verified(a)
		if err != nil {
			return ErrState
		}
		if err := checkVersion(installed, replacement); err != nil {
			return err
		}
		return updateMachine(ctx, installed, replacement)
	})
}

func updateMachine(ctx context.Context, installed, replacement string) error {
	root, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return ErrState
	}
	admin, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return ErrState
	}
	dir := root + `\taskto\node`
	programs, err := winsec.OpenPrograms(dir, admin)
	if err != nil {
		return err
	}
	defer programs.Close()
	for path := filepath.Dir(dir); path != filepath.Dir(path); path = filepath.Dir(path) {
		if err := winsec.CheckOwnedDir(path, admin); err != nil {
			return err
		}
	}
	manager, err := mgr.Connect()
	if err != nil {
		return ErrState
	}
	defer func() { _ = manager.Disconnect() }()
	handle, err := manager.OpenService(GateName)
	if err != nil {
		return ErrState
	}
	defer handle.Close()
	config, err := handle.Config()
	if err != nil || config.StartType != mgr.StartAutomatic || config.ServiceType != windows.SERVICE_WIN32_OWN_PROCESS || !strings.EqualFold(config.ServiceStartName, "LocalSystem") ||
		config.BinaryPathName != windows.ComposeCommandLine([]string{dir + `\` + live, "node", "supervise"}) {
		return ErrConflict
	}
	return updateSelf(ctx, programs, service{handle}, installed, replacement, admin)
}
