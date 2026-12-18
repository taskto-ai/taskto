package wininstall

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/nodes"
	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/winsec"
)

var ErrDoctor = errors.New("some Windows paired computer checks failed")

type checks struct {
	phase                                                                                                                                                              func() (string, error)
	admin                                                                                                                                                              bool
	system, uac, token, program, service, records, hidden, rights, gate, credential, supervisor, gateProcess, nodeSession, nodeState, protection, desktop, chrome, git func() error
}

func (c checks) report(out io.Writer) error {
	var failed bool
	for _, item := range []struct {
		code  string
		admin bool
		soft  bool
		run   func() error
	}{
		{"windows", false, false, c.system},
		{"uac", false, false, c.uac},
		{"node-token", false, false, c.token},
		{"program", false, false, c.program},
		{"service", true, false, c.service},
		{"records", true, false, c.records},
		{"installation", true, false, nil},
		{"gate-hidden", true, false, c.hidden},
		{"gate-rights", true, false, c.rights},
		{"gate-state", true, false, c.gate},
		{"credential", true, false, c.credential},
		{"supervisor", true, false, c.supervisor},
		{"gate-process", true, false, c.gateProcess},
		{"node-session", true, false, c.nodeSession},
		{"node-state", true, false, c.nodeState},
		{"process-protection", true, false, c.protection},
		{"desktop", false, true, c.desktop},
		{"chrome", false, true, c.chrome},
		{"git", false, true, c.git},
		{"server", false, false, nil},
		{"tunnel", false, false, nil},
	} {
		result := "not-checked"
		switch {
		case item.admin && !c.admin:
			result = "needs-admin"
		case item.code == "installation" && c.phase != nil:
			phase, err := c.phase()
			item.code, result = phaseResult(phase, err)
			if result == "failed" {
				failed = true
			}
		case item.run != nil:
			result = "ok"
			if err := item.run(); err != nil {
				result = "not-checked"
				if !item.soft && !errors.Is(err, errNotChecked) {
					failed = true
					result = "failed"
				}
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

func phaseResult(phase string, err error) (string, string) {
	if err == nil {
		switch phase {
		case "":
			return "install-missing", "failed"
		case "account":
			return "install-account", "failed"
		case "recorded":
			return "install-recorded", "failed"
		case "prepared":
			return "install-prepared", "failed"
		case "removing":
			return "uninstall-pending", "failed"
		case "done":
			return "install-complete", "ok"
		}
	}
	return "install-invalid", "failed"
}

func machinePhase() (string, error) {
	r, err := Machine()
	if err != nil {
		return "", err
	}
	i, _, err := r.Read()
	return i.Phase, err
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
		return err
	}
	want, err := digest(running, owner)
	if err != nil || want != current {
		return ErrDoctor
	}
	return nil
}

func inspectProgram() error {
	b, err := installedFiles()
	if err != nil {
		return ErrDoctor
	}
	if ok, err := b.inspect(); err != nil || !ok {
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

func inspectRights() error {
	r, err := Machine()
	if err != nil {
		return err
	}
	a, err := r.installed()
	if err != nil {
		return err
	}
	return localGate().verify(a.GateSID, false)
}

func inspectNodeState() error {
	r, err := Machine()
	if err != nil {
		return err
	}
	a, err := r.installed()
	if err != nil {
		return err
	}
	sid, err := windows.StringToSid(a.Person.SID)
	if err != nil {
		return ErrIdentity
	}
	local, err := personLocalData()
	if err != nil {
		return err
	}
	return nodeStateAt(local, sid)
}

func nodeStateAt(localAppData string, person *windows.SID) error {
	err := winsec.Private{Owner: person}.CheckDir(filepath.Join(localAppData, "taskto", "node"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func Doctor(out io.Writer) error {
	token := windows.GetCurrentProcessToken()
	c := checks{
		phase:       machinePhase,
		admin:       privcheck.Administrator(token),
		system:      func() error { return supportedOS(windows.RtlGetVersion()) },
		uac:         privcheck.CheckUAC,
		program:     inspectProgram,
		service:     func() error { return diagnoseService(false) },
		supervisor:  func() error { return diagnoseService(true) },
		records:     inspectRecords,
		hidden:      inspectHidden,
		rights:      inspectRights,
		gate:        func() error { return inspectGate(false) },
		credential:  func() error { return inspectGate(true) },
		gateProcess: func() error { return probeRunning(true) },
		nodeSession: func() error { return probeRunning(false) },
		nodeState:   inspectNodeState,
		protection:  inspectNodeProtection,
		desktop:     nodes.WindowsDisplayFound,
		chrome:      nodes.WindowsChromeFound,
		git:         nodes.GitForWindows,
	}
	if !c.admin {
		c.token = func() error { return privcheck.CheckNode(token) }
	}
	return c.report(out)
}
