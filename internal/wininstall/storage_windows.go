package wininstall

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/winsec"
)

func absent(err error) bool {
	return errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND)
}

func gateAccess(write bool, work func() error) error {
	if !privcheck.Administrator(windows.GetCurrentProcessToken()) {
		return ErrAdmin
	}
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		err := asBackup(write, work)
		if windows.RevertToSelf() == nil {
			runtime.UnlockOSThread()
		} else {
			err = ErrAdmin
		}
		done <- err
	}()
	return <-done
}

func asBackup(write bool, work func() error) error {
	var process, copyToken windows.Token
	if windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_DUPLICATE, &process) != nil {
		return ErrAdmin
	}
	defer process.Close()
	const access = windows.TOKEN_IMPERSONATE | windows.TOKEN_ADJUST_PRIVILEGES | windows.TOKEN_QUERY
	if windows.DuplicateTokenEx(process, access, nil, windows.SecurityImpersonation, windows.TokenImpersonation, &copyToken) != nil {
		return ErrAdmin
	}
	defer copyToken.Close()
	names := []string{"SeBackupPrivilege"}
	if write {
		names = append(names, "SeRestorePrivilege")
	}
	for _, name := range names {
		p := windows.Tokenprivileges{PrivilegeCount: 1}
		p.Privileges[0].Attributes = windows.SE_PRIVILEGE_ENABLED
		if windows.LookupPrivilegeValue(nil, windows.StringToUTF16Ptr(name), &p.Privileges[0].Luid) != nil ||
			windows.AdjustTokenPrivileges(copyToken, false, &p, 0, nil, nil) != nil {
			return ErrAdmin
		}
	}
	if windows.SetThreadToken(nil, copyToken) != nil {
		return ErrAdmin
	}
	return work()
}

func (r Records) gate(sid string, write bool, work func(winsec.Private, string) error) error {
	owner, err := windows.StringToSid(sid)
	if err != nil || !validSID(sid) || winsec.CheckOwnedDir(r.parent, r.policy.Owner) != nil {
		return ErrConflict
	}
	return gateAccess(write, func() error {
		return work(winsec.Private{Gate: true, Owner: owner}, filepath.Join(r.parent, "node-gate"))
	})
}

func (r Records) gateState(sid string) (present, credential bool, err error) {
	if sid == "" {
		if !absent(winsec.CheckOwnedDir(filepath.Join(r.parent, "node-gate"), r.policy.Owner)) {
			return false, false, ErrConflict
		}
		return false, false, nil
	}
	err = r.gate(sid, false, func(p winsec.Private, dir string) error {
		paired, err := p.InspectGate(dir)
		if absent(err) {
			return nil
		}
		if err != nil {
			return ErrConflict
		}
		present, credential = true, paired
		return nil
	})
	return
}

func inspectGate(credential bool) error {
	r, err := Machine()
	if err != nil {
		return err
	}
	a, err := r.installed()
	if err != nil {
		return err
	}
	present, paired, err := r.gateState(a.GateSID)
	if err != nil || !present || (credential && !paired) {
		return ErrDoctor
	}
	return nil
}

func (r Records) prepareGate(ctx context.Context, a Accounts) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !a.valid() {
		return ErrIdentity
	}
	return r.gate(a.GateSID, true, func(p winsec.Private, dir string) error {
		if err := p.EnsureDir(dir); err != nil {
			return err
		}
		_, err := p.InspectGate(dir)
		return err
	})
}

func (r Records) removeGate(ctx context.Context, sid string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return r.gate(sid, true, func(p winsec.Private, dir string) error { return p.RemoveGate(dir) })
}

type programFiles struct {
	root, source string
	admin        *windows.SID
}

func installedFiles() (programFiles, error) {
	path, err := programPath()
	if err != nil {
		return programFiles{}, ErrState
	}
	admin, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return programFiles{}, ErrState
	}
	source, err := os.Executable()
	if err != nil || !strings.EqualFold(filepath.Ext(source), ".exe") {
		return programFiles{}, ErrState
	}
	root := filepath.Dir(filepath.Dir(filepath.Dir(path)))
	for _, start := range []string{root, filepath.Dir(source)} {
		if err := checkOwnedAncestors(start, admin); err != nil {
			return programFiles{}, ErrConflict
		}
	}
	return programFiles{root, source, admin}, nil
}

func walkAncestors(start string, check func(string) error) error {
	for dir := start; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if err := check(dir); err != nil {
			return err
		}
	}
	return nil
}

func checkOwnedAncestors(start string, admin *windows.SID) error {
	return walkAncestors(start, func(dir string) error { return winsec.CheckOwnedDir(dir, admin) })
}

func (b programFiles) directory() string { return filepath.Join(b.root, "taskto", "node") }

func (b programFiles) opened(create bool) (*winsec.Programs, error) {
	if err := winsec.CheckOwnedDir(b.root, b.admin); err != nil {
		return nil, ErrConflict
	}
	check := winsec.CheckOwnedDir
	if create {
		check = winsec.EnsureInstallRoot
	}
	for _, dir := range []string{filepath.Dir(b.directory()), b.directory()} {
		if err := check(dir, b.admin); err != nil {
			return nil, err
		}
	}
	return winsec.OpenPrograms(b.directory(), b.admin)
}

func (b programFiles) discardStaged() error {
	p, err := b.opened(false)
	if absent(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer p.Close()
	for _, name := range []string{next, backup} {
		if err := p.Remove(name); err != nil {
			return err
		}
	}
	return nil
}

func (b programFiles) open(create bool) (*winsec.Programs, error) {
	p, err := b.opened(create)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{next, backup} {
		f, err := p.Open(name)
		if f != nil {
			_ = f.Close()
		}
		if !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			p.Close()
			return nil, ErrConflict
		}
	}
	return p, nil
}

func (b programFiles) inspect() (bool, error) {
	p, err := b.open(false)
	if absent(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer p.Close()
	err = comparePrograms(filepath.Join(b.directory(), live), b.source, b.admin)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return false, nil
	}
	if err != nil {
		return false, ErrConflict
	}
	return true, nil
}

func (b programFiles) install(ctx context.Context) error {
	f, err := winsec.OpenOwned(filepath.Dir(b.source), filepath.Base(b.source), b.admin)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	p, err := b.open(true)
	if err != nil {
		return err
	}
	defer p.Close()
	return p.Stage(live, f)
}

func (b programFiles) remove(ctx context.Context) error {
	p, err := b.open(false)
	if err != nil {
		return err
	}
	defer p.Close()
	want, err := digest(b.source, b.admin)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return p.RemoveInstalled(want)
}
