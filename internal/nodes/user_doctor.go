//go:build linux || darwin

package nodes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/nodemodels"
	"taskto.ai/taskto/internal/nodereport"
	"taskto.ai/taskto/internal/nodes/update"
)

var (
	errUserDoctorState      = errors.New("the entry is missing, not this account's or not private")
	errUserDoctorProgram    = errors.New("the installed program is missing, not this account's or writable by others")
	errUserDoctorUnit       = errors.New("the service file is not the one this version writes")
	errUserDoctorNotService = errors.New("no service")
	errUserDoctorDisabled   = errors.New("disabled by you")
	errUserDoctorLinger     = errors.New("linger off")
)

type userDoctorHost struct {
	userServiceHost
	uid      int
	reach    func(server string) error
	now      func() time.Time
	clis     func() int
	chrome   func() error
	display  func() error
	awake    func() bool
	acl      func() error
	update   func() error
	terminal func() (bool, error)
	model    func() (string, error)
}

type userDoctorCheck struct {
	id, what, fix, hint string
	run                 func() error
}

type userDoctorResult struct {
	check  userDoctorCheck
	status string
	note   string
}

const (
	userDoctorInstall = "run taskto node install"
	userDoctorAbsent  = "no service is installed: the taskto app runs the node, or " + userDoctorInstall
	userDoctorPair    = "pair this computer with taskto node pair --server <url>"
)

func (h userDoctorHost) statePath() string { return nodeStatePath(h.home) }

func (h userDoctorHost) openStateDir() (*os.File, error) {
	fd, err := unix.Open(h.statePath(), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errUserDoctorState
	}
	file := os.NewFile(uintptr(fd), "state")
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || int64(st.Uid) != int64(h.uid) || st.Mode&07777 != 0o700 {
		_ = file.Close()
		return nil, errUserDoctorState
	}
	return file, nil
}

func (h userDoctorHost) checkState() error {
	dir, err := h.openStateDir()
	if err != nil {
		return err
	}
	if err := dir.Close(); err != nil {
		return err
	}
	if h.acl() != nil {
		return errUserDoctorState
	}
	return nil
}

func (h userDoctorHost) checkCredential() error {
	dir, err := h.openStateDir()
	if err != nil {
		return errDoctorNotChecked
	}
	defer func() { _ = dir.Close() }()
	var st unix.Stat_t
	if err := unix.Fstatat(int(dir.Fd()), gateCredentialName, &st, unix.AT_SYMLINK_NOFOLLOW); errors.Is(err, unix.ENOENT) {
		return errUserDoctorNotPaired
	} else if err != nil {
		return errUserDoctorState
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || int64(st.Uid) != int64(h.uid) || st.Mode&07777 != 0o600 || st.Nlink != 1 || st.Size == 0 || st.Size > gateRecordLimit || h.acl() != nil {
		return errUserDoctorState
	}
	return nil
}

var errUserDoctorNotPaired = fmt.Errorf("%w: not paired", errDoctorNotChecked)

func (h userServiceHost) absent(steps []nodeStateStep, name string) bool {
	dir, err := h.openSteps(steps, false)
	if err != nil {
		return errors.Is(err, fs.ErrNotExist)
	}
	defer func() { _ = dir.Close() }()
	_, err = dir.Lstat(name)
	return errors.Is(err, fs.ErrNotExist)
}

func (h userServiceHost) notInstalled() bool {
	return h.absent(h.backend.programSteps(), userProgramName) && h.absent(h.backend.unitSteps(), h.backend.unitName())
}

func (h userDoctorHost) checkProgram() error {
	if h.notInstalled() {
		return errDoctorNotChecked
	}
	bin, err := h.openSteps(h.backend.programSteps(), false)
	if err != nil {
		return errUserDoctorProgram
	}
	defer func() { _ = bin.Close() }()
	info, err := bin.Lstat(userProgramName)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o022 != 0 || info.Mode().Perm()&0o100 == 0 || !ownedByThisUser(info) {
		return errUserDoctorProgram
	}
	return nil
}

func (h userDoctorHost) checkService() error {
	dir, err := h.openSteps(h.backend.unitSteps(), false)
	if err != nil {
		return errUserDoctorNotService
	}
	defer func() { _ = dir.Close() }()
	file, err := openUnitFile(dir, h.backend.unitName(), h.uid)
	if errors.Is(err, fs.ErrNotExist) {
		return errUserDoctorNotService
	}
	if err != nil {
		return errUserDoctorUnit
	}
	defer func() { _ = file.Close() }()
	want := h.backend.unit(h.programPath())
	got, err := io.ReadAll(io.LimitReader(file, int64(len(want))+1))
	if err != nil || !bytes.Equal(got, want) {
		return errUserDoctorUnit
	}
	facts := h.backend.inspect()
	switch {
	case facts.dropIn:
		return errUserDoctorUnit
	case facts.disabled:
		return errUserDoctorDisabled
	case !facts.loaded || !facts.active:
		return errDoctorFailed
	}
	return nil
}

func openUnitFile(dir *os.Root, name string, uid int) (*os.File, error) {
	held, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer func() { _ = held.Close() }()
	fd, err := unix.Openat(int(held.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, fs.ErrNotExist
	}
	if err != nil {
		return nil, errUserDoctorUnit
	}
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || int64(st.Uid) != int64(uid) || st.Mode&0o022 != 0 {
		_ = unix.Close(fd)
		return nil, errUserDoctorUnit
	}
	return os.NewFile(uintptr(fd), name), nil
}

func (h userDoctorHost) checkUpdate() error {
	if h.update == nil {
		return errDoctorNotChecked
	}
	return h.update()
}

func productionUpdateCheck(running string) func() error {
	return func() error {
		src, err := update.NewSource()
		if err != nil || !src.Signing() {
			return errDoctorNotChecked
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		rel, err := src.Latest(ctx)
		switch update.CodeOf(err) {
		case "":
		case update.CodeSignatureInvalid, update.CodeManifestInvalid, update.CodeProtocol, update.CodeExpired:
			return errDoctorFailed
		default:
			return errDoctorNotChecked
		}
		if verdict, err := update.Judge(running, rel); err != nil || verdict == update.Newer {
			return errDoctorNotChecked
		}
		return nil
	}
}

func (h userDoctorHost) checkLinger() error {
	facts := h.backend.inspect()
	if !facts.lingerApplies || facts.lingerOn {
		return nil
	}
	return errUserDoctorLinger
}

func (h userDoctorHost) tunnel() (GateStatus, StatusState) {
	dir, err := h.openStateDir()
	if err != nil {
		return GateStatus{}, StatusMissing
	}
	defer func() { _ = dir.Close() }()
	return readUserStatus(dir, uint32(int64(h.uid)&math.MaxUint32), h.now())
}

func readUserStatus(dir *os.File, uid uint32, now time.Time) (GateStatus, StatusState) {
	fd, err := unix.Openat(int(dir.Fd()), gateStatusName, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return GateStatus{}, StatusMissing
	}
	if err != nil {
		return GateStatus{}, StatusInvalid
	}
	file := os.NewFile(uintptr(fd), "status")
	defer func() { _ = file.Close() }()
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != uid || st.Mode&07777 != 0o600 || st.Nlink != 1 || st.Size == 0 || st.Size > gateStatusLimit {
		return GateStatus{}, StatusInvalid
	}
	data, err := io.ReadAll(io.LimitReader(file, gateStatusLimit+1))
	if err != nil || len(data) > gateStatusLimit {
		return GateStatus{}, StatusInvalid
	}
	status, err := parseGateStatus(data)
	if err != nil || status.Written.After(now.Add(gateStatusSkew)) {
		return GateStatus{}, StatusInvalid
	}
	if now.Sub(status.Written) > gateStatusStale {
		return status, StatusStale
	}
	return status, StatusCurrent
}

func (h userDoctorHost) checks(server string) []userDoctorCheck {
	noService := "no service: run taskto node serve yourself, or " + userDoctorInstall
	if h.notInstalled() {
		noService = userDoctorAbsent
	}
	return []userDoctorCheck{
		{id: "kind", what: "this is a user-mode install, with no protected install on this computer", fix: "remove the protected install with sudo taskto node uninstall, or use sudo taskto node doctor", run: func() error { return refuseProtectedInstall(h.marker) }},
		{id: "privileges", what: "this account is not root, and has no passwordless sudo or doas beyond a list you accepted here", fix: "the node refuses to work here: read taskto node sudo-rules, which shows what can be accepted, or use an account without them", run: h.privileges},
		{id: "program", what: "the installed program is yours and nobody else can write it", fix: userDoctorInstall, hint: userDoctorAbsent, run: h.checkProgram},
		{id: "service", what: "the service file is the one this version writes, with no drop-in, and the service is enabled and running", fix: userDoctorInstall + ", or see the service's log", hint: noService, run: h.checkService},
		{id: "linger", what: "the node keeps running when you are signed out", fix: "", hint: "linger off: to keep it running when you are signed out, run sudo loginctl enable-linger", run: h.checkLinger},
		{id: "state", what: "the state directory is yours and private", fix: userDoctorInstall, run: h.checkState},
		{id: "credential", what: "the credential is a private file of yours", fix: userDoctorPair, hint: "not paired: " + userDoctorPair, run: h.checkCredential},
		{id: "tunnel", what: "the last tunnel state is recent", fix: "run taskto node unpair, then pair again", hint: "the node has not written a recent state", run: func() error {
			status, state := h.tunnel()
			switch state {
			case StatusCurrent:
				switch status.Tunnel {
				case TunnelConnected:
					return nil
				case TunnelConnecting, TunnelRetrying, TunnelUnpaired, TunnelNoWorkspaces:
					return errDoctorNotChecked
				}
				return errUserDoctorTunnel
			case StatusInvalid:
				return errDoctorFailed
			}
			return errDoctorNotChecked
		}},
		{id: "clis", what: "a coding CLI is found and trusted", hint: "none was found in the places the node looks", run: func() error {
			if h.clis() == 0 {
				return errDoctorNotChecked
			}
			return nil
		}},
		{id: "chrome", what: "Chrome is found and trusted", hint: "none was found", run: func() error {
			if h.chrome() != nil {
				return errDoctorNotChecked
			}
			return nil
		}},
		{id: "display", what: "a screen for the browser is available", hint: "none is available: the browser answers that it has no display", run: func() error {
			if h.display() != nil {
				return errDoctorNotChecked
			}
			return nil
		}},
		{id: "awake", what: "the computer can be kept awake during a turn", hint: keepAwakeProgram + " is not available", run: func() error {
			if !h.awake() {
				return errDoctorNotChecked
			}
			return nil
		}},
		{id: "update", what: "the signed manifest is reachable and this is the newest release", hint: "not checked: this build pins no signing key, the release can't be reached, or a newer release exists: taskto node update --check says which", run: h.checkUpdate},
		{id: "terminal", what: h.terminalText(), fix: "repair node.json by hand; until then no terminal opens", run: func() error {
			if _, err := h.terminals(); err != nil {
				return errDoctorFailed
			}
			return nil
		}},
		{id: "model", what: h.modelText(), fix: "repair node.json and model-key by hand, or run taskto node model set again; until then no model answers", run: func() error {
			if _, err := h.modelAddress(); err != nil {
				return errDoctorFailed
			}
			return nil
		}},
		{id: "server", what: "the server answers through the egress rules", fix: "check the address and this computer's network", hint: "pass --server <url> to check", run: func() error {
			if server == "" {
				return errDoctorNotChecked
			}
			return h.reach(server)
		}},
	}
}

func (h userDoctorHost) terminals() (bool, error) {
	if h.terminal == nil {
		return false, nil
	}
	return h.terminal()
}

func (h userDoctorHost) terminalText() string {
	switch on, err := h.terminals(); {
	case err != nil:
		return "the switch for terminals can be read"
	case on:
		return "terminals are on: you can open a shell here from taskto, and taskto node terminal off ends it"
	}
	return "terminals are off: nobody can open a shell here from taskto"
}

func (h userDoctorHost) modelAddress() (string, error) {
	if h.model == nil {
		return "", nil
	}
	return h.model()
}

func (h userDoctorHost) modelText() string {
	switch address, err := h.modelAddress(); {
	case err != nil:
		return "the model's address can be read"
	case address != "":
		return "a model address is set: taskto can use " + address + ", and taskto node model off ends that"
	}
	return "no model address is set: taskto uses no model of this computer"
}

var errUserDoctorTunnel = errors.New("the tunnel is not connected")

func (h userDoctorHost) results(server string) ([]userDoctorResult, bool) {
	failed := false
	var results []userDoctorResult
	for _, check := range h.checks(server) {
		result := userDoctorResult{check: check, status: "ok"}
		switch err := check.run(); {
		case err == nil:
		case errors.Is(err, errDoctorNotChecked), errors.Is(err, errUserDoctorNotService), errors.Is(err, errUserDoctorDisabled), errors.Is(err, errUserDoctorLinger):
			result.status, result.note = "not-checked", check.hint
			if errors.Is(err, errUserDoctorDisabled) {
				result.note = "disabled by you: switch it back on in System Settings, under Login Items, or with systemctl --user enable"
			}
		default:
			result.status, result.note, failed = "failed", check.fix, true
		}
		results = append(results, result)
	}
	return results, failed
}

func (h userDoctorHost) status() nodereport.Status { return tunnelReport(h.tunnel()) }

func (r userDoctorResult) report() nodereport.Check {
	check := nodereport.Check{Code: r.check.id, Result: r.status, What: r.check.what, Note: r.note}
	if r.status == string(DoctorFailed) {
		check.Note, check.Fix = "", r.note
	}
	return check
}

func userDoctorOn(h userDoctorHost, server string, asJSON bool, out io.Writer) error {
	results, failed := h.results(server)
	if asJSON {
		report := nodereport.Doctor{OK: !failed, Checks: make([]nodereport.Check, len(results)), Status: h.status()}
		for i, result := range results {
			report.Checks[i] = result.report()
		}
		if err := nodereport.Write(out, report); err != nil {
			return err
		}
	} else {
		for _, result := range results {
			line := result.check.id + ": " + result.check.what
			if result.note != "" {
				line += "; " + result.note
			}
			if _, err := fmt.Fprintf(out, "%s %s\n", result.status, line); err != nil {
				return err
			}
		}
	}
	if failed {
		return errDoctorFailed
	}
	return nil
}

func productionUserDoctorHost(out io.Writer) (userDoctorHost, error) {
	uid := effectiveUID()
	home, err := lookupHome(uid)
	if err != nil {
		return userDoctorHost{}, fmt.Errorf("the account's home directory is unknown: %w", err)
	}
	dirs := nodeCLISearchDirs(home)
	return userDoctorHost{
		userServiceHost: newProductionUserHost(uid, home, out),
		uid:             uid,
		reach:           probeServer,
		acl:             func() error { return refuseSharedACL(nodeStatePath(home)) },
		update:          productionUpdateCheck(NodeVersion),
		now:             time.Now,
		terminal: func() (bool, error) {
			settings, _, err := readConfigAt(nodeStatePath(home))
			return settings.Terminals, err
		},
		model: func() (string, error) {
			root, err := os.OpenRoot(nodeStatePath(home))
			if err != nil {
				return "", err
			}
			defer func() { _ = root.Close() }()
			declared, on, err := NodeModel(root)
			if err != nil || !on {
				return "", err
			}
			program := string(declared.Program)
			if declared.Program == nodemodels.Other {
				program = "another program"
			}
			return program + " at " + declared.Address.String(), nil
		},
		clis: func() int { return len(findNodeCLIs(dirs)) },
		chrome: func() error {
			explicit := ""
			if settings, found, err := readConfigAt(nodeStatePath(home)); err == nil && found {
				explicit = settings.Browser.Chrome
			}
			_, err := browser.FindChrome(explicit, strings.Join(dirs, ":"))
			return err
		},
		display: func() error {
			if shown, err := DiscoverDisplay(); err != nil || len(shown) == 0 {
				return errDoctorNotChecked
			}
			return nil
		},
		awake: func() bool {
			for _, dir := range userToolDirs {
				if info, err := os.Lstat(filepath.Join(dir, keepAwakeProgram)); err == nil && info.Mode().IsRegular() {
					return true
				}
			}
			return false
		},
	}, nil
}

func readConfigAt(statePath string) (NodeSettings, bool, error) {
	root, err := os.OpenRoot(statePath)
	if err != nil {
		return NodeSettings{}, false, err
	}
	defer func() { _ = root.Close() }()
	return readNodeConfig(root)
}
