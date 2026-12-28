package nodes

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"time"

	"taskto.ai/taskto/internal/nodereport"
)

type windowsCheckText struct{ what, note, fix string }

const (
	windowsInstallFix   = "run taskto node install"
	windowsAbsentNote   = "no service is installed: the taskto app runs the node, or " + windowsInstallFix
	windowsProtectedFix = "run taskto node install --protected from an elevated console"
)

var windowsChecks = map[string]windowsCheckText{
	"install-kind":   {"this is a user-mode install, with no protected install on this computer", "", "remove the protected install from an elevated console with taskto node uninstall"},
	"not-privileged": {"this program is not elevated, and Windows asks before it gives administrator rights", "", "the node refuses to start here: start it without administrator rights, with User Account Control on"},
	"program":        {"the installed program is yours and nobody else can write it", windowsAbsentNote, windowsInstallFix},
	"service":        {"the node starts when you sign in, and is running", windowsAbsentNote, windowsInstallFix},
	"state":          {"the state directory is yours and private", "", windowsInstallFix},
	"credential":     {"the credential is a private file of yours", "not paired", "run taskto node unpair, then pair again"},
	"tunnel":         {"the last tunnel state is connected", "the node has not written a state", "check this computer's network, or run taskto node unpair and pair again"},
	"terminal":       {"terminals are on: you can open a shell here from taskto", "terminals are off: nobody can open a shell here from taskto", "repair node.json by hand; until then no terminal opens"},
	"model":          {"a model address is set: taskto can use the model program there", "no model address is set: taskto uses no model of this computer", "repair node.json and model-key by hand, or run taskto node model set again; until then no model answers"},
	"chrome":         {"Chrome is found and trusted", "none was found", ""},
	"desktop":        {"a screen for the browser is available", "none is available: the browser answers that it has no display", ""},
	"git":            {"Git for Windows is found and trusted", "none was found", ""},
	"keep-awake":     {"the computer can be kept awake during a turn", "not checked on Windows", ""},
	"update":         {"this is the newest release", "taskto node update --check says", ""},
	"server":         {"the server answers", "not checked on Windows", ""},

	"windows":            {"this version of Windows is supported", "", "the node needs Windows 10 22H2, Windows 11 or Windows Server 2022"},
	"uac":                {"Windows asks before it gives administrator rights", "", "turn User Account Control on"},
	"node-token":         {"the node runs with no administrator rights", "", "run the node as an ordinary account"},
	"records":            {"the install's records match this computer", "", windowsProtectedFix},
	"install":            {"the protected install is complete", "", windowsProtectedFix},
	"gate-hidden":        {"the credential's account is hidden", "", windowsProtectedFix},
	"gate-rights":        {"the credential's account has only the rights it needs", "", windowsProtectedFix},
	"gate-state":         {"the credential's directory is private", "", windowsProtectedFix},
	"supervisor":         {"the node's service answers", "", windowsProtectedFix},
	"gate-process":       {"the credential's process runs as its own account", "", windowsProtectedFix},
	"node-session":       {"the node runs in your session", "you are not signed in, or the node is not running", windowsProtectedFix},
	"node-state":         {"the node's directory is private", "", windowsProtectedFix},
	"process-protection": {"the credential's process is closed to other programs", "", windowsProtectedFix},
}

func windowsCheck(result, code string) (nodereport.Check, bool) {
	switch {
	case code == "installation", code == "uninstall-pending", strings.HasPrefix(code, "install-") && code != "install-kind":
		code = "install"
	}
	text, known := windowsChecks[code]
	if !known || !slices.Contains(doctorStates, DoctorState(result)) {
		return nodereport.Check{}, false
	}
	check := nodereport.Check{Code: code, Result: result, What: text.what}
	switch DoctorState(result) {
	case DoctorFailed:
		check.Fix = text.fix
	case DoctorNotChecked:
		check.Note = text.note
	case DoctorNeedsAdmin:
		check.Note = "run taskto node doctor from an elevated console to check"
	}
	return check, true
}

func WriteWindowsDoctorJSON(out io.Writer, doctor func(io.Writer) error, status nodereport.Status) error {
	var text bytes.Buffer
	failure := doctor(&text)
	report := nodereport.Doctor{OK: failure == nil, Checks: []nodereport.Check{}, Status: status}
	lines := bufio.NewScanner(&text)
	for lines.Scan() {
		result, code, _ := strings.Cut(lines.Text(), " ")
		if check, known := windowsCheck(result, code); known {
			report.Checks = append(report.Checks, check)
		}
	}
	if len(report.Checks) == 0 && failure != nil {
		return failure
	}
	return errors.Join(nodereport.Write(out, report), failure)
}

func DoctorNodeJSON(out io.Writer) error {
	state, err := OpenNodeState()
	if err != nil {
		return err
	}
	defer func() { _ = state.Close() }()
	return productionInstaller(state, nil).doctorJSON(out, time.Now())
}

func (i userInstaller) doctorJSON(out io.Writer, now time.Time) error {
	return WriteWindowsDoctorJSON(out, i.doctor, tunnelReport(readWindowsStatus(i.state, now)))
}

func ProtectedDoctorStatus() nodereport.Status {
	return nodereport.Status{State: string(StatusNotChecked)}
}

func readWindowsStatus(state *NodeState, now time.Time) (GateStatus, StatusState) {
	data, found, err := readStateFile(state, windowsStatusName, windowsStatusName, 1024)
	if err != nil {
		return GateStatus{}, StatusInvalid
	}
	if !found {
		return GateStatus{}, StatusMissing
	}
	var status struct {
		Tunnel  TunnelCode `json:"tunnel"`
		Written time.Time  `json:"written"`
	}
	if json.Unmarshal(data, &status) != nil || !slices.Contains(tunnelCodes, status.Tunnel) || status.Written.IsZero() || status.Written.After(now.Add(gateStatusSkew)) {
		return GateStatus{}, StatusInvalid
	}
	last := GateStatus{Tunnel: status.Tunnel, Written: status.Written}
	if now.Sub(status.Written) > gateStatusStale {
		return last, StatusStale
	}
	return last, StatusCurrent
}
