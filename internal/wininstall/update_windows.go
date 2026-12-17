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

type serviceControl interface {
	Query() (svc.Status, error)
	Control(svc.Cmd) (svc.Status, error)
	Start(...string) error
}

type service struct {
	handle serviceControl
}

func (s service) running(ctx context.Context, want bool) error {
	var process windows.Handle
	defer func() {
		if process != 0 {
			_ = windows.CloseHandle(process)
		}
	}()
	var pid uint32
	var since time.Time
	sent := false
	for ctx.Err() == nil {
		status, err := s.handle.Query()
		if err != nil {
			return err
		}
		switch status.State {
		case svc.Running:
			if process == 0 {
				pid = status.ProcessId
				if pid == 0 {
					return ErrUpdate
				}
				process, err = windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
				if err != nil {
					return err
				}
				since = time.Now()
			}
			state, err := windows.WaitForSingleObject(process, 0)
			if err != nil || state != uint32(windows.WAIT_TIMEOUT) || pid != status.ProcessId {
				return ErrUpdate
			}
			if want {
				if time.Since(since) >= 2*time.Second {
					return nil
				}
			} else if !sent {
				if _, err := s.handle.Control(svc.Stop); err != nil {
					return err
				}
				sent = true
			}
		case svc.Stopped:
			if !want {
				if process == 0 {
					return nil
				}
				state, err := windows.WaitForSingleObject(process, 0)
				if err != nil {
					return err
				}
				if state == windows.WAIT_OBJECT_0 {
					return nil
				}
			} else {
				if sent || process != 0 {
					return ErrUpdate
				}
				if err := s.handle.Start(); err != nil {
					return err
				}
				sent = true
			}
		case svc.StartPending:
			if want && process != 0 {
				return ErrUpdate
			}
		case svc.StopPending:
			if want {
				if process != 0 {
					return ErrUpdate
				}
			} else if process == 0 && status.ProcessId != 0 {
				process, err = windows.OpenProcess(windows.SYNCHRONIZE, false, status.ProcessId)
				if err != nil && !errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
					return err
				}
				pid = status.ProcessId
			}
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
		a, err := r.installed()
		if err != nil {
			return err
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
	if err := checkOwnedAncestors(filepath.Dir(dir), admin); err != nil {
		return err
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
	if err := checkService(handle, filepath.Join(dir, live)); err != nil {
		return err
	}
	if err := recoverStaged(ctx, programs, service{handle}); err != nil {
		return err
	}
	return updateSelf(ctx, programs, service{handle}, installed, replacement, admin)
}
