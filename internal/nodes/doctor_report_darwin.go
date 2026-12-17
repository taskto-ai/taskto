package nodes

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	idProgram   = "/usr/bin/id"
	sudoProgram = "/usr/bin/sudo"
)

var jobProgramLine = regexp.MustCompile(`(?m)^\tprogram = (.+)$`)

func runIDTool(args ...string) (string, error) {
	if len(args) != 2 || args[0] != "-Gn" || !validDirectoryName(args[1]) {
		return "", errToolRefused
	}
	return runClosedTool(idProgram, args)
}

func runSudoList(args ...string) (string, error) {
	if len(args) != 4 || args[0] != "-n" || args[1] != "-l" || args[2] != "-U" || !validDirectoryName(args[3]) {
		return "", errToolRefused
	}
	return runClosedTool(sudoProgram, args)
}

func doctorProcessPath(pid int) (string, error) {
	raw, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil || len(raw) <= 4 {
		return "", err
	}
	path, _, _ := strings.Cut(string(raw[4:]), "\x00")
	if resolved, err := filepath.EvalSymlinks(path); err == nil && filepath.IsAbs(path) {
		path = resolved
	}
	return path, nil
}

func listDoctorProcesses() ([]doctorProcess, error) {
	all, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	found := make([]doctorProcess, 0, len(all))
	for _, p := range all {
		pid := int(p.Proc.P_pid)
		path, _ := doctorProcessPath(pid)
		found = append(found, doctorProcess{pid: pid, ppid: int(p.Eproc.Ppid), path: path})
	}
	return found, nil
}

func (h macDoctorHost) logAndRotation() error {
	if err := h.logFile(); err != nil {
		return err
	}
	return h.rotationEntry()
}

func (h macDoctorHost) logFile() error {
	var st unix.Stat_t
	if err := unix.Lstat(canonicalInstallPath(h.paths.log), &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != installOwnerUID || st.Nlink != 1 || st.Mode&07777 != logFileMode {
		return errDoctorCheck
	}
	return h.noACL(canonicalInstallPath(h.paths.log))
}

func (h macDoctorHost) rotationEntry() error {
	var st unix.Stat_t
	have, _, err := fileDigest(filepath.Dir(h.paths.newsyslog), filepath.Base(h.paths.newsyslog))
	if err != nil || have != sha256Hex(h.paths.newsyslogBytes()) {
		return errDoctorCheck
	}
	if err = unix.Lstat(canonicalInstallPath(h.paths.newsyslog), &st); err != nil || st.Gid != installOwnerGID || st.Mode&07777 != plistMode {
		return errDoctorCheck
	}
	return nil
}

func (h macDoctorHost) session(s *macDoctorState) error {
	there, err := h.launchctl.domainExists(sessionDomain(s.rec.PersonUID))
	if err != nil {
		return errDoctorCheck
	}
	if !there {
		return errDoctorNotChecked
	}
	printed, _, err := h.launchctl.loaded(h.sessionTargetOf(s.rec.PersonUID))
	if err != nil || !h.sessionJobIsInstalled(printed) {
		return errDoctorCheck
	}
	pid, ok := systemJobProcess(printed)
	if !ok {
		return errDoctorCheck
	}
	if got, err := h.running(pid); err != nil || got != s.rec.CDHash {
		return errDoctorCheck
	}
	return nil
}

func (h macDoctorHost) sandboxApplied() error {
	applied, known := h.sandbox()
	switch {
	case !known:
		return errDoctorNotChecked
	case !applied:
		return errDoctorCheck
	}
	return nil
}

func (h macDoctorHost) checks(server string) []macDoctorCheck {
	var s macDoctorState
	afterRecords := func(run func(*macDoctorState) error) func() error {
		return func() error {
			if !s.usable {
				return errDoctorNotChecked
			}
			return run(&s)
		}
	}
	const fixRecords = "fix the install records first"
	var items backgroundItemsState
	itemsRead := false
	backgroundItems := func() backgroundItemsState {
		if !itemsRead {
			items, itemsRead = h.backgroundItemsState(), true
		}
		return items
	}
	unlessDisabled := func(run func(*macDoctorState) error) func(*macDoctorState) error {
		return func(s *macDoctorState) error {
			if backgroundItems() == backgroundItemsDisabled {
				return errDoctorDisabled
			}
			return run(s)
		}
	}
	return []macDoctorCheck{
		{id: "platform", what: "this is macOS 14 or later on Apple silicon, with launchd as process 1", fix: "this needs macOS 14 or later on Apple silicon", run: h.platform},
		{id: "sip", what: "System Integrity Protection is on", fix: "turn System Integrity Protection on: this node is not run without it", run: h.sip},
		{id: "records", what: "the install records are complete and agree with each other", fix: doctorInstall, root: true, run: func() error { return h.records(&s) }},
		{id: "service", what: "the daemon is loaded and runs the installed program", fix: doctorUpdate + ", or " + doctorOnLog, hint: fixRecords, root: true, run: afterRecords(unlessDisabled(h.serviceRuns))},
		{id: "unit", what: "the service files are the ones this version writes and no other job runs the program", fix: doctorInstall, hint: fixRecords, root: true, run: afterRecords(h.unit)},
		{id: "background-items", what: "the daemon is not switched off in Login Items and Extensions", fix: doctorInstall, hint: "switch it on in System Settings, under Login Items and Extensions", root: true, run: func() error { return backgroundItems().err() }},
		{id: "program", what: "the installed program is the recorded one, signed with the hardened runtime, root's with mode 0755 and not quarantined", fix: doctorUpdate, hint: fixRecords, root: true, run: afterRecords(h.program)},
		{id: "accounts", what: "the gate's account and the person's match the records, with no extra group and no sudo rule", fix: doctorInstall, hint: fixRecords, root: true, run: afterRecords(h.accounts)},
		{id: "gate-state", what: "the gate's state is its own, private, and kept out of Time Machine and Spotlight", fix: doctorInstall, hint: "pair this computer, or " + fixRecords, root: true, run: afterRecords(h.gateState)},
		{id: "log", what: "the log is root's and private, and its rotation entry is the one this version writes", fix: doctorInstall, run: func() error { return h.logAndRotation() }},
		{id: "session", what: "the node runs in the person's session", fix: "the supervisor starts it: " + doctorOnLog, hint: "the person is not signed in, or " + fixRecords, root: true, run: afterRecords(unlessDisabled(h.session))},
		{id: "sandbox", what: "the gate's sandbox profile was applied", fix: "the sandbox was not applied: " + doctorOnLog, hint: "the supervisor does not report it", run: h.sandboxApplied},
		{id: "server", what: "the server answers through the egress rules", fix: "check the address and this computer's network", hint: "pass --server <url> to check", run: func() error {
			if server == "" {
				return errDoctorNotChecked
			}
			return h.reach(server)
		}},
		{id: "tunnel", what: "the last tunnel state", hint: "the gate keeps none that doctor can read: " + doctorOnLog, run: func() error { return errDoctorNotChecked }},
	}
}

func (h macDoctorHost) results(server string) ([]macDoctorResult, bool) {
	return classifyChecks(h.checks(server), h.root())
}

func classifyChecks(checks []macDoctorCheck, root bool) ([]macDoctorResult, bool) {
	failed := false
	var results []macDoctorResult
	for _, check := range checks {
		result := macDoctorResult{check: check, result: doctorOKResult}
		switch err := check.runIfAllowed(root); {
		case err == nil:
		case errors.Is(err, errDoctorNeedsAdmin):
			result.result, result.note = doctorNeedsAdmin, "run with sudo to check"
		case errors.Is(err, errDoctorNotChecked):
			result.result, result.note = doctorNotCheckedText, check.hint
		case errors.Is(err, errDoctorDisabled):
			result.result, result.note = doctorDisabledResult, check.hint
		default:
			result.result, result.note, failed = doctorFailedResult, check.fix, true
		}
		results = append(results, result)
	}
	return results, failed
}

var errDoctorNeedsAdmin = errors.New("needs an administrator")

func (c macDoctorCheck) runIfAllowed(root bool) error {
	if c.root && !root {
		return errDoctorNeedsAdmin
	}
	return c.run()
}

func doctorOnMac(h macDoctorHost, server string, asJSON bool, out io.Writer) error {
	results, failed := h.results(server)
	if asJSON {
		report := macDoctorReport{OK: !failed, Checks: make([]macDoctorCheckJSON, len(results))}
		for i, r := range results {
			report.Checks[i] = macDoctorCheckJSON{Code: r.check.id, Result: r.result}
		}
		data, err := json.Marshal(report)
		if err != nil {
			return err
		}
		if _, err = fmt.Fprintf(out, "%s\n", data); err != nil {
			return err
		}
	} else {
		for _, r := range results {
			line := r.check.id + ": " + r.check.what
			if r.note != "" {
				line += "; " + r.note
			}
			if _, err := fmt.Fprintf(out, "%s %s\n", r.result, line); err != nil {
				return err
			}
		}
	}
	if failed {
		return errDoctorFailed
	}
	return nil
}

type macDoctorCheckJSON struct {
	Code   string `json:"code"`
	Result string `json:"result"`
}

type macDoctorReport struct {
	OK     bool                 `json:"ok"`
	Checks []macDoctorCheckJSON `json:"checks"`
}

func newMacDoctorHost(paths daemonPaths) macDoctorHost {
	return macDoctorHost{
		paths:    paths,
		load:     paths.loadRecord,
		intent:   directoryAccounts{dir: paths.nodeDir, account: paths.account}.intent,
		metadata: func() (supervisorMetadata, error) { return readSupervisorMetadataAt(paths.metadata()) },
		witness: func() ([]byte, error) {
			return readRootFileAt(filepath.Join(paths.nodeDir, filepath.Base(accountWitnessPath)), accountWitnessLimit)
		},
		agents:    doctorLaunchAgents,
		jobDirs:   productionJobDirs,
		acl:       grantsOthers,
		writable:  pathWritableByACL,
		plist:     runPlutil,
		root:      func() bool { return unix.Geteuid() == 0 },
		platform:  productionDoctorPlatform,
		sip:       readSystemIntegrityProtection,
		launchctl: runLaunchctl,
		codesign:  runCodesign,
		idTool:    runIDTool,
		sudoTool:  runSudoList,
		dscl:      runDscl,
		running:   inspectRunningProgram,
		processes: listDoctorProcesses,
		own:       os.Getpid,
		protect:   productionSourceProtection(),
		reach:     probeServer,
		sandbox:   func() (bool, bool) { return false, false },
	}
}

func productionJobDirs(home string) []string {
	return []string{"/Library/LaunchDaemons", doctorLaunchAgents, filepath.Join(home, "Library", "LaunchAgents")}
}

func productionMacDoctorHost() macDoctorHost { return newMacDoctorHost(productionDaemonPaths()) }

func Doctor(server string, asJSON bool, out io.Writer) error {
	return doctorOnMac(productionMacDoctorHost(), server, asJSON, out)
}
