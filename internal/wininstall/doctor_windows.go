package wininstall

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/winsec"
)

var ErrDoctor = errors.New("some Windows paired computer checks failed")

type checks struct {
	admin                                                 bool
	system, uac, token, program, service, records, hidden func() error
}

func (c checks) report(out io.Writer) error {
	var failed bool
	for _, item := range []struct {
		code  string
		admin bool
		run   func() error
	}{
		{"windows", false, c.system},
		{"uac", false, c.uac},
		{"node-token", false, c.token},
		{"program", false, c.program},
		{"service", true, c.service},
		{"records", true, c.records},
		{"gate-hidden", true, c.hidden},
		{"gate-rights", true, nil},
		{"gate-state", true, nil},
		{"credential", true, nil},
		{"supervisor", true, nil},
		{"process-protection", false, nil},
		{"desktop", false, nil},
		{"chrome", false, nil},
		{"git", false, nil},
		{"server", false, nil},
		{"tunnel", false, nil},
	} {
		result := "not-checked"
		switch {
		case item.admin && !c.admin:
			result = "needs-admin"
		case item.run != nil:
			result = "ok"
			if item.run() != nil {
				failed = true
				result = "failed"
			}
		}
		if _, err := fmt.Fprintln(out, result, item.code); err != nil {
			return err
		}
	}
	if failed {
		return ErrDoctor
	}
	return nil
}

func supportedOS(v *windows.OsVersionInfoEx) error {
	if v != nil && v.MajorVersion >= 10 && ((v.ProductType == 1 && v.BuildNumber >= 19045) || (v.ProductType == 3 && v.BuildNumber >= 20348)) {
		return nil
	}
	return ErrDoctor
}

func programPath() (string, error) {
	root, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "taskto", "node", live), nil
}

func digest(path string, owner *windows.SID) ([sha256.Size]byte, error) {
	var sum [sha256.Size]byte
	f, err := winsec.OpenOwned(filepath.Dir(path), filepath.Base(path), owner)
	if err != nil {
		return sum, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil || n == 0 {
		return sum, ErrDoctor
	}
	h.Sum(sum[:0])
	return sum, nil
}

func comparePrograms(installed, running string, owner *windows.SID) error {
	current, err := digest(installed, owner)
	if err != nil {
		return ErrDoctor
	}
	want, err := digest(running, owner)
	if err != nil || want != current {
		return ErrDoctor
	}
	return nil
}

func inspectProgram() error {
	path, err := programPath()
	if err != nil {
		return ErrDoctor
	}
	admin, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return ErrDoctor
	}
	for dir := filepath.Dir(path); filepath.Dir(dir) != dir; dir = filepath.Dir(dir) {
		if winsec.CheckOwnedDir(dir, admin) != nil {
			return ErrDoctor
		}
	}
	running, err := os.Executable()
	if err != nil {
		return ErrDoctor
	}
	return comparePrograms(path, running, admin)
}

func inspectService() error {
	path, err := programPath()
	if err != nil {
		return ErrDoctor
	}
	manager, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return ErrDoctor
	}
	defer func() { _ = windows.CloseServiceHandle(manager) }()
	handle, err := windows.OpenService(manager, windows.StringToUTF16Ptr(GateName), windows.SERVICE_QUERY_CONFIG|windows.SERVICE_QUERY_STATUS|windows.READ_CONTROL)
	if err != nil {
		return ErrDoctor
	}
	s := &mgr.Service{Name: GateName, Handle: handle}
	defer s.Close()
	if checkService(s, path) != nil {
		return ErrDoctor
	}
	status, err := s.Query()
	if err != nil || status.State != svc.Running || status.ProcessId == 0 {
		return ErrDoctor
	}
	return nil
}

func (r Records) installed() (Accounts, error) {
	intent, a, err := r.Read()
	if err != nil || intent.Phase != "done" {
		return Accounts{}, ErrState
	}
	account, err := GateAccount()
	if err != nil || !intent.Owns(account) {
		return Accounts{}, ErrConflict
	}
	sid, err := windows.StringToSid(a.Person.SID)
	if err != nil {
		return Accounts{}, ErrIdentity
	}
	person, err := profile(sid)
	if err != nil || person != a.Person {
		return Accounts{}, ErrIdentity
	}
	return a, nil
}

func inspectRecords() error {
	r, err := Machine()
	if err != nil {
		return err
	}
	_, err = r.installed()
	return err
}

func inspectHidden() error {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, "SOFTWARE\\Microsoft\\Windows NT\\CurrentVersion\\Winlogon\\SpecialAccounts\\UserList", registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return ErrDoctor
	}
	defer key.Close()
	value, kind, err := key.GetIntegerValue(GateName)
	if err != nil || kind != registry.DWORD || value != 0 {
		return ErrDoctor
	}
	return nil
}

func Doctor(out io.Writer) error {
	token := windows.GetCurrentProcessToken()
	c := checks{
		admin:   privcheck.Administrator(token),
		system:  func() error { return supportedOS(windows.RtlGetVersion()) },
		uac:     privcheck.CheckUAC,
		program: inspectProgram,
		service: inspectService,
		records: inspectRecords,
		hidden:  inspectHidden,
	}
	if !c.admin {
		c.token = func() error { return privcheck.CheckNode(token) }
	}
	return c.report(out)
}
