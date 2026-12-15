package nodes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

var (
	errDoctorFailed     = errors.New("some checks failed")
	errDoctorNotChecked = errors.New("not checked")
	errDoctorState      = errors.New("the entry is missing, not the gate account's or not private")
	errDoctorServer     = errors.New("the server did not answer")
	errDoctorRecords    = errors.New("the recorded accounts do not match the accounts now")
	errDoctorProgram    = errors.New("the installed program is not this program")
	errDoctorUnit       = errors.New("the service file is not the one this version writes")
	errDoctorAccount    = errors.New("no usable gate account")
)

type doctorHost struct {
	nodeHost
	uid               func() int
	initIsSystemd     func() bool
	supervisorReplies func() bool
	program           func() error
	unit              func() error
	records           func() (supervisorMetadata, error)
	stateDir          func(supervisorMetadata) error
	credential        func(supervisorMetadata) error
	reach             func(server string) error
	status            func(supervisorMetadata) (GateStatus, StatusState)
}

type doctorCheck struct {
	id, what, fix, hint string
	root                bool
	run                 func() error
}

const (
	doctorInstall = "run sudo taskto node install; on a computer installed before, run sudo taskto node uninstall and the two commands it prints first, then pair again"
	doctorUnitFix = "remove the taskto-node.service.d directory from systemd's unit directories if there is one, then " + doctorInstall
	doctorEnable  = "run sudo systemctl enable --now taskto-node"
	doctorLog     = "see journalctl -u taskto-node"
)

func yes(ok func() bool) func() error {
	return func() error {
		if ok() {
			return nil
		}
		return errDoctorFailed
	}
}

func (h doctorHost) checks(server string) ([]doctorCheck, func() doctorStatus) {
	var recorded supervisorMetadata
	recordsUsable := false
	status := func() doctorStatus {
		switch {
		case !h.root():
			return doctorStatus{State: StatusNeedsRoot}
		case !recordsUsable:
			return doctorStatus{State: StatusNotChecked}
		}
		found, state := h.status(recorded)
		if state != StatusCurrent && state != StatusStale {
			return doctorStatus{State: state}
		}
		return doctorStatus{State: state, Server: &found.Server, Tunnel: found.Tunnel, Written: found.Written.UTC().Format(time.RFC3339)}
	}
	afterRecords := func(run func(supervisorMetadata) error) func() error {
		return func() error {
			if !recordsUsable {
				return errDoctorNotChecked
			}
			return run(recorded)
		}
	}
	return []doctorCheck{
		{id: "systemd", what: "systemd runs on this computer", fix: "this computer needs systemd", run: yes(func() bool { return h.systemd() && h.initIsSystemd() })},
		{id: "kernel", what: "the kernel is Linux 5.11 or later", fix: "this needs Linux 5.11 or later", run: h.kernel},
		{id: "handoff", what: "the protected handoff policy is on (Yama ptrace_scope of 1 or more)", fix: "set kernel.yama.ptrace_scope to 1 or more", run: h.policy},
		{id: "program", what: "the installed program is root's, unchangeable by others and this program", fix: doctorInstall, run: h.program},
		{id: "unit", what: "the service file is the one this version writes, with no drop-in", fix: doctorUnitFix, run: h.unit},
		{id: "account", what: "the gate account exists, is not root and is not this account", fix: doctorInstall, run: h.gateAccount},
		{id: "service", what: "the service is enabled and running", fix: doctorEnable + ", or " + doctorLog, run: h.serviceRuns},
		{id: "records", what: "the recorded accounts match the accounts now", fix: doctorInstall, root: true, run: func() (err error) {
			if recorded, err = h.records(); err == nil {
				err = h.recordsMatch(recorded)
			}
			recordsUsable = err == nil
			return err
		}},
		{id: "state", what: "the gate's state directory is the gate account's and private", fix: doctorInstall, hint: "fix the recorded accounts first", root: true, run: afterRecords(h.stateDir)},
		{id: "credential", what: "the gate holds a credential", fix: "pair this computer with sudo taskto node pair", hint: "fix the recorded accounts first", root: true, run: afterRecords(h.credential)},
		{id: "supervisor", what: "the supervisor answers on its control socket", fix: "the service is not running: " + doctorLog, root: true, run: yes(h.supervisorReplies)},
		{id: "server", what: "the server answers through the egress rules", fix: "check the address and this computer's network", hint: "pass --server <url> to check", run: func() error {
			if server == "" {
				return errDoctorNotChecked
			}
			return h.reach(server)
		}},
		{id: "tunnel", what: "the last tunnel state", hint: "the gate keeps none that doctor can read: " + doctorLog, run: func() error { return errDoctorNotChecked }},
	}, status
}

type doctorStatus struct {
	State   StatusState `json:"state"`
	Server  *string     `json:"server,omitempty"`
	Tunnel  TunnelCode  `json:"tunnel,omitempty"`
	Written string      `json:"written,omitempty"`
}

type doctorResult struct {
	check  doctorCheck
	status string
	note   string
}

func (h doctorHost) results(server string) ([]doctorResult, doctorStatus, bool) {
	checks, status := h.checks(server)
	failed := false
	results := make([]doctorResult, 0, len(checks))
	for _, check := range checks {
		result := doctorResult{check: check, status: "ok"}
		if check.root && !h.root() {
			result.status, result.note = "needs-root", "run with sudo to check"
		} else if err := check.run(); errors.Is(err, errDoctorNotChecked) {
			result.status, result.note = "not-checked", check.hint
		} else if err != nil {
			result.status, result.note, failed = "failed", check.fix, true
		}
		results = append(results, result)
	}
	return results, status(), failed
}

func doctorOn(h doctorHost, server string, out io.Writer) error {
	results, _, failed := h.results(server)
	for _, result := range results {
		line := result.check.id + ": " + result.check.what
		if result.note != "" {
			line += "; " + result.note
		}
		_, _ = fmt.Fprintf(out, "%s %s\n", result.status, line)
	}
	if failed {
		return errDoctorFailed
	}
	return nil
}

type doctorCheckJSON struct {
	Code   string `json:"code"`
	Result string `json:"result"`
}

type doctorReport struct {
	OK     bool              `json:"ok"`
	Checks []doctorCheckJSON `json:"checks"`
	Status doctorStatus      `json:"status"`
}

func doctorJSONOn(h doctorHost, server string, out io.Writer) error {
	results, status, failed := h.results(server)
	report := doctorReport{OK: !failed, Checks: make([]doctorCheckJSON, len(results)), Status: status}
	for i, result := range results {
		report.Checks[i] = doctorCheckJSON{Code: result.check.id, Result: result.status}
	}
	data, err := json.Marshal(report)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, "%s\n", data); err != nil {
		return err
	}
	if failed {
		return errDoctorFailed
	}
	return nil
}

func (h doctorHost) gateAccount() error {
	accounts, err := h.accounts()
	if err != nil {
		return err
	}
	gate := accounts[installerGateAccount]
	if gate.uid == 0 || gate.gid == 0 || int(gate.uid) == h.uid() {
		return errDoctorAccount
	}
	return nil
}

func (h doctorHost) serviceRuns() error {
	if err := h.tool("systemctl", "is-enabled", "--quiet", nodeUnitName); err != nil {
		return err
	}
	return h.tool("systemctl", "is-active", "--quiet", nodeUnitName)
}

func (h doctorHost) recordsMatch(m supervisorMetadata) error {
	accounts, err := h.accounts()
	if err != nil {
		return err
	}
	if gate, ok := accounts[installerGateAccount]; !ok || gate.uid != m.GateUID || gate.gid != m.GateGID {
		return errDoctorRecords
	}
	for _, person := range accounts {
		if person.uid == m.NodeUID && person.gid == m.NodeGID && person.home == m.NodeHome {
			return nil
		}
	}
	return errDoctorRecords
}

func Doctor(server string, asJSON bool, out io.Writer) error {
	if asJSON {
		return doctorJSONOn(productionDoctorHost(), server, out)
	}
	return doctorOn(productionDoctorHost(), server, out)
}

func productionDoctorHost() doctorHost {
	return doctorHost{
		nodeHost:          productionNodeHost(),
		uid:               unix.Getuid,
		initIsSystemd:     func() bool { return initIsSystemd("/proc/1/comm") },
		supervisorReplies: func() bool { return supervisorReplies(filepath.Join(pairControlDir, pairControlSocket)) },
		program:           checkInstalledProgram,
		unit:              checkInstalledUnit,
		records:           func() (supervisorMetadata, error) { return readSupervisorMetadataAt(supervisorMetadataPath) },
		stateDir:          func(m supervisorMetadata) error { return checkGateStateEntry(GateStatePath, m, unix.S_IFDIR, 0700) },
		credential: func(m supervisorMetadata) error {
			return checkGateStateEntry(filepath.Join(GateStatePath, gateCredentialName), m, unix.S_IFREG, 0600)
		},
		reach: probeServer,
		status: func(m supervisorMetadata) (GateStatus, StatusState) {
			return readGateStatusAt(GateStatePath, m, checkRootAncestors, time.Now())
		},
	}
}

func checkGateStateEntry(path string, m supervisorMetadata, kind uint32, mode uint32) error {
	return checkGateStateEntryWith(path, m, kind, mode, checkRootAncestors)
}

func checkGateStateEntryWith(path string, m supervisorMetadata, kind uint32, mode uint32, ancestors func(string) error) error {
	if kind == unix.S_IFREG {
		if err := checkGateStateEntryWith(filepath.Dir(path), m, unix.S_IFDIR, 0700, ancestors); err != nil {
			return err
		}
	} else if err := ancestors(path); err != nil {
		return err
	}
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil || st.Mode&unix.S_IFMT != kind || st.Uid != m.GateUID || st.Gid != m.GateGID || st.Mode&07777 != mode || (kind == unix.S_IFREG && (st.Nlink != 1 || st.Size == 0 || st.Size > gateRecordLimit)) {
		return errDoctorState
	}
	return nil
}

func rootAncestors(path string) []string {
	dirs := []string{"/"}
	current := ""
	for _, part := range strings.Split(strings.Trim(filepath.Dir(path), "/"), "/") {
		if part == "" {
			break
		}
		current += "/" + part
		dirs = append(dirs, current)
	}
	return dirs
}

func checkRootAncestors(path string) error {
	return checkRootDirectories(rootAncestors(path)...)
}

func checkRootDirectories(dirs ...string) error {
	for _, dir := range dirs {
		var st unix.Stat_t
		if err := unix.Lstat(dir, &st); err != nil {
			return err
		}
		if err := checkRootDirectory(&st); err != nil {
			return err
		}
	}
	return nil
}

func openRootFile(path string) (*os.File, error) {
	return openRootFileWith(path, checkRootAncestors)
}

func openRootFileWith(path string, ancestors func(string) error) (*os.File, error) {
	if err := ancestors(path); err != nil {
		return nil, err
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), "installed file")
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != 0 || st.Mode&0022 != 0 {
		_ = file.Close()
		return nil, errUntrustedInstallPath
	}
	return file, nil
}

func checkInstalledProgram() error {
	installed, err := openRootFile(nodeExecutable)
	if err != nil {
		return err
	}
	defer func() { _ = installed.Close() }()
	self, err := openRunningProgram()
	if err != nil {
		return err
	}
	defer func() { _ = self.Close() }()
	return sameContent(installed, self)
}

func sameContent(a, b io.Reader) error {
	first, second := sha256.New(), sha256.New()
	if _, err := io.Copy(first, a); err != nil {
		return err
	}
	if _, err := io.Copy(second, b); err != nil {
		return err
	}
	if !bytes.Equal(first.Sum(nil), second.Sum(nil)) {
		return errDoctorProgram
	}
	return nil
}

func checkInstalledUnit() error {
	return checkInstalledUnitAt(filepath.Join(nodeUnitDir, nodeUnitName), checkRootAncestors, unitSearchDirs)
}

func checkInstalledUnitAt(path string, ancestors func(string) error, searched []string) error {
	file, err := openRootFileWith(path, ancestors)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	if err := unitMatches(file); err != nil {
		return err
	}
	return noUnitDropIns(searched...)
}

var unitSearchDirs = []string{
	"/etc/systemd/system.control", "/run/systemd/system.control", "/run/systemd/transient",
	"/run/systemd/generator.early", "/etc/systemd/system", "/run/systemd/system",
	"/run/systemd/generator", "/usr/local/lib/systemd/system", "/usr/lib/systemd/system",
	"/lib/systemd/system", "/run/systemd/generator.late", "/etc/systemd/system.attached",
	"/run/systemd/system.attached",
}

func noUnitDropIns(dirs ...string) error {
	for _, dir := range dirs {
		var st unix.Stat_t
		err := unix.Lstat(filepath.Join(dir, nodeUnitName+".d"), &st)
		if !errors.Is(err, unix.ENOENT) && !errors.Is(err, unix.ENOTDIR) {
			return errDoctorUnit
		}
	}
	return nil
}

func unitMatches(file io.Reader) error {
	data, err := io.ReadAll(io.LimitReader(file, int64(len(nodeUnit))+1))
	if err != nil {
		return err
	}
	if string(data) != nodeUnit {
		return errDoctorUnit
	}
	return nil
}

func probeServer(server string) error {
	return probeServerWith(pairHTTPSClient, pairLoopbackClient, server)
}

func probeServerWith(secure, loopback *http.Client, server string) error {
	if validPairServer(server) != nil {
		return errPairRequest
	}
	target, err := url.Parse(server)
	if err != nil {
		return err
	}
	client := secure
	if target.Scheme == "http" {
		client = loopback
	}
	ctx, cancel := context.WithTimeout(context.Background(), pairHTTPTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(server, "/")+"/healthz", nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return errDoctorServer
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errDoctorServer
	}
	return nil
}

func initIsSystemd(commPath string) bool {
	fd, err := unix.Open(commPath, unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	defer func() { _ = unix.Close(fd) }()
	var comm [32]byte
	n, err := unix.Read(fd, comm[:])
	return err == nil && strings.TrimSpace(string(comm[:n])) == "systemd"
}

func supervisorReplies(socket string) bool {
	conn, err := (&net.Dialer{Timeout: 2 * time.Second}).Dial("unix", socket)
	if err != nil {
		return false
	}
	defer func() { _ = conn.Close() }()
	unixConn, ok := conn.(*net.UnixConn)
	if !ok || unixConn.CloseWrite() != nil || conn.SetReadDeadline(time.Now().Add(2*time.Second)) != nil {
		return false
	}
	var one [1]byte
	n, err := conn.Read(one[:])
	return n == 0 && errors.Is(err, io.EOF)
}
