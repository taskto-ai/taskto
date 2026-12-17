package nodes

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	doctorDisabledHeader = "disabled services = {"
	doctorOKResult       = "ok"
	doctorFailedResult   = "failed"
	doctorNeedsAdmin     = "needs-admin"
	doctorNotCheckedText = "not-checked"
	doctorDisabledResult = "disabled-by-person"
	doctorLaunchd        = "launchd"
	doctorQuarantine     = "com.apple.quarantine"
	doctorPlistLimit     = 32 << 10
	doctorLaunchAgents   = "/Library/LaunchAgents"

	doctorInstall = "run sudo taskto node uninstall, then sudo taskto node install"
	doctorUpdate  = "run sudo taskto node update"
	doctorOnLog   = "see the node's log file in the Console app"
)

var (
	errDoctorCheck    = errors.New("the check failed")
	errDoctorDisabled = errors.New("the daemon is switched off by the person")
)

type doctorProcess struct {
	pid, ppid int
	path      string
}

type macDoctorHost struct {
	paths     daemonPaths
	root      func() bool
	platform  func() error
	sip       func() error
	launchctl toolFunc
	codesign  toolFunc
	idTool    toolFunc
	sudoTool  toolFunc
	dscl      dsclFunc
	running   func(pid int) (string, error)
	processes func() ([]doctorProcess, error)
	own       func() int
	protect   sourceProtection
	reach     func(server string) error
	sandbox   func() (applied, known bool)
	load      func() (daemonRecord, bool, error)
	intent    func() (installIntent, bool, error)
	metadata  func() (supervisorMetadata, error)
	witness   func() ([]byte, error)
	agents    string
	jobDirs   func(home string) []string
	acl       func(path string) (bool, error)
	writable  func(path string) (bool, error)
	plist     toolFunc
}

type macDoctorCheck struct {
	id, what, fix, hint string
	root                bool
	run                 func() error
}

type macDoctorState struct {
	rec     daemonRecord
	meta    supervisorMetadata
	intent  installIntent
	witness accountWitness
	usable  bool
}

type macDoctorResult struct {
	check  macDoctorCheck
	result string
	note   string
}

func (h macDoctorHost) directory() directoryAccounts {
	return directoryAccounts{run: h.dscl, dir: h.paths.nodeDir, account: h.paths.account}
}

func (r daemonRecord) doctorComplete() bool {
	return r.Updating == "" && r.UpdatingProgram == "" && r.CDHash != "" && r.Program != "" && r.DaemonPlist != "" && r.SessionPlist != "" &&
		r.NewsyslogFile != "" && r.Log == madeMade && r.StateDir == madeMade && r.Metadata == madeMade
}

func (h macDoctorHost) noACL(path string) error {
	if has, err := h.acl(path); err != nil || has {
		return errDoctorCheck
	}
	return nil
}

func (h macDoctorHost) records(s *macDoctorState) error {
	rec, found, err := h.load()
	if err != nil || !found || rec.Phase != phaseLoaded || !rec.doctorComplete() {
		return errDoctorCheck
	}
	meta, err := h.metadata()
	if err != nil {
		return err
	}
	intent, found, err := h.intent()
	if err != nil || !found || intent.Phase != phaseRecorded {
		return errDoctorCheck
	}
	data, err := h.witness()
	if err != nil {
		return err
	}
	witness, err := decodeAccountWitness(data)
	if err != nil {
		return err
	}
	consistent := meta.GateUID == intent.UID && meta.GateGID == intent.GID && meta.NodeUID == rec.PersonUID &&
		meta.NodeUID != 0 && meta.NodeUID != meta.GateUID && witness.NodeUID == rec.PersonUID && witness.NodeLogin == rec.Person &&
		witness.NodeHome == meta.NodeHome && witness.NodeGeneratedUID != "" && witness.GateGeneratedUID == intent.UserGeneratedUID
	if !consistent || !h.recordedFilesMatch(rec) {
		return errDoctorCheck
	}
	*s = macDoctorState{rec: rec, meta: meta, intent: intent, witness: witness, usable: true}
	return nil
}

func (h macDoctorHost) recordedFilesMatch(r daemonRecord) bool {
	for _, file := range []struct{ path, digest string }{
		{h.paths.program, r.Program}, {h.paths.daemonPlist, r.DaemonPlist}, {h.paths.sessionPlist, r.SessionPlist}, {h.paths.newsyslog, r.NewsyslogFile},
	} {
		have, found, err := fileDigest(filepath.Dir(file.path), filepath.Base(file.path))
		if err != nil || !found || have != file.digest {
			return false
		}
	}
	return true
}

func checkDoctorPlatform(arch, version string, arm64 uint32, init string) error {
	if arm64 != 1 || init != doctorLaunchd {
		return errDaemonPlatform
	}
	return checkMacOS(arch, version)
}

func productionDoctorPlatform() error {
	version, err := unix.Sysctl("kern.osproductversion")
	if err != nil {
		return errDaemonPlatform
	}
	arm64, err := unix.SysctlUint32("hw.optional.arm64")
	if err != nil {
		return errDaemonPlatform
	}
	first, err := unix.SysctlKinfoProc("kern.proc.pid", 1)
	if err != nil {
		return errDaemonPlatform
	}
	name := make([]byte, 0, len(first.Proc.P_comm))
	for _, c := range first.Proc.P_comm {
		if c == 0 {
			break
		}
		name = append(name, c)
	}
	return checkDoctorPlatform(runtime.GOARCH, version, arm64, string(name))
}

func (h macDoctorHost) serviceRuns(s *macDoctorState) error {
	printed, _, err := h.launchctl.loaded(systemDomain + "/" + h.paths.label)
	if err != nil {
		return errDoctorCheck
	}
	pid, ok := systemJobProcess(printed)
	program := jobProgramLine.FindStringSubmatch(printed)
	if !ok || program == nil || program[1] != h.paths.program {
		return errDoctorCheck
	}
	got, err := h.running(pid)
	if err != nil || got != s.rec.CDHash {
		return errDoctorCheck
	}
	if installed, err := h.paths.installedCDHash(h.codesign); err != nil || installed != s.rec.CDHash {
		return errDoctorCheck
	}
	return nil
}

func (h macDoctorHost) serviceFilesAreTemplates() error {
	for _, file := range h.paths.serviceFiles()[:2] {
		have, _, err := fileDigest(filepath.Dir(file.path), filepath.Base(file.path))
		if err != nil || have != sha256Hex(file.data) {
			return errDoctorCheck
		}
		var st unix.Stat_t
		if err = unix.Lstat(canonicalInstallPath(file.path), &st); err != nil || st.Gid != installOwnerGID || uint32(st.Mode)&07777 != file.mode {
			return errDoctorCheck
		}
		if writable, err := h.writable(canonicalInstallPath(file.path)); err != nil || writable {
			return errDoctorCheck
		}
	}
	if pathPresent(filepath.Join(h.agents, h.paths.sessionLabel()+".plist")) {
		return errDoctorCheck
	}
	return nil
}

func (h macDoctorHost) jobPID(target string) int {
	printed, there, err := h.launchctl.loaded(target)
	if err != nil || !there {
		return 0
	}
	pid, _ := systemJobProcess(printed)
	return pid
}

func (h macDoctorHost) unit(s *macDoctorState) error {
	if err := h.serviceFilesAreTemplates(); err != nil {
		return err
	}
	all, err := h.processes()
	if err != nil {
		return errDoctorCheck
	}
	roots := map[int]bool{}
	for _, pid := range []int{h.own(), h.jobPID(systemDomain + "/" + h.paths.label), h.jobPID(h.sessionTargetOf(s.rec.PersonUID))} {
		roots[pid] = true
	}
	if otherProgramRuns(all, canonicalInstallPath(h.paths.program), roots) {
		return errDoctorCheck
	}
	return h.noStrayJobFile(s.meta.NodeHome)
}

func (h macDoctorHost) noStrayJobFile(home string) error {
	own := map[string]bool{h.paths.daemonPlist: true, h.paths.sessionPlist: true}
	for _, dir := range h.jobDirs(home) {
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return errDoctorCheck
		}
		for _, entry := range entries {
			path := filepath.Join(dir, entry.Name())
			var st unix.Stat_t
			if own[path] || !strings.HasSuffix(entry.Name(), ".plist") || unix.Lstat(path, &st) != nil || uint32(st.Mode)&unix.S_IFMT != unix.S_IFREG {
				continue
			}
			if st.Size > doctorPlistLimit {
				return errDoctorCheck
			}
			converted, err := h.plist("-convert", "xml1", "-o", "-", "--", path)
			if err != nil {
				return errDoctorCheck
			}
			executable, found, err := plistExecutable([]byte(converted))
			if err != nil || (found && h.isInstalledProgram(executable)) {
				return errDoctorCheck
			}
		}
	}
	return nil
}

func (h macDoctorHost) isInstalledProgram(executable string) bool {
	installed := canonicalInstallPath(h.paths.program)
	if !filepath.IsAbs(executable) {
		return filepath.Base(executable) == filepath.Base(installed)
	}
	resolved, err := filepath.EvalSymlinks(executable)
	if err != nil {
		resolved = filepath.Clean(executable)
	}
	if resolved == installed {
		return true
	}
	a, errA := os.Stat(executable)
	b, errB := os.Stat(installed)
	return errA == nil && errB == nil && os.SameFile(a, b)
}

func (h macDoctorHost) sessionTargetOf(uid uint32) string {
	return sessionDomain(uid) + "/" + h.paths.sessionLabel()
}

func otherProgramRuns(all []doctorProcess, program string, roots map[int]bool) bool {
	parents := make(map[int]int, len(all))
	for _, p := range all {
		parents[p.pid] = p.ppid
	}
	for _, p := range all {
		if p.path != program {
			continue
		}
		owned := false
		for pid, depth := p.pid, 0; pid > 1 && depth < 64 && !owned; pid, depth = parents[pid], depth+1 {
			owned = roots[pid]
		}
		if !owned {
			return true
		}
	}
	return false
}

type backgroundItemsState int

const (
	backgroundItemsEnabled backgroundItemsState = iota
	backgroundItemsDisabled
	backgroundItemsUnknown
)

var disabledEntry = regexp.MustCompile(`^\s+"([^"]+)"\s*=>\s*(\w+)$`)

func parseBackgroundItems(listed, label string) backgroundItemsState {
	lines := strings.Split(strings.TrimSpace(listed), "\n")
	if len(lines) < 2 || lines[0] != doctorDisabledHeader || strings.TrimSpace(lines[len(lines)-1]) != "}" {
		return backgroundItemsUnknown
	}
	state, seen := backgroundItemsEnabled, false
	for _, line := range lines[1 : len(lines)-1] {
		entry := disabledEntry.FindStringSubmatch(line)
		if entry == nil {
			return backgroundItemsUnknown
		}
		var entryState backgroundItemsState
		switch entry[2] {
		case "disabled", "true":
			entryState = backgroundItemsDisabled
		case "enabled", "false":
			entryState = backgroundItemsEnabled
		default:
			return backgroundItemsUnknown
		}
		if entry[1] != label {
			continue
		}
		if seen && state != entryState {
			return backgroundItemsUnknown
		}
		state, seen = entryState, true
	}
	return state
}

func (h macDoctorHost) backgroundItemsState() backgroundItemsState {
	listed, err := h.launchctl("print-disabled", systemDomain)
	if err != nil {
		return backgroundItemsUnknown
	}
	return parseBackgroundItems(listed, h.paths.label)
}

func (s backgroundItemsState) err() error {
	switch s {
	case backgroundItemsEnabled:
		return nil
	case backgroundItemsDisabled:
		return errDoctorDisabled
	}
	return errDoctorCheck
}

func (h macDoctorHost) program(s *macDoctorState) error {
	installed, err := h.paths.installedCDHash(h.codesign)
	if err != nil || installed != s.rec.CDHash {
		return errDoctorCheck
	}
	digest, found, err := h.paths.installedProgramDigest()
	if err != nil || !found || digest != s.rec.Program {
		return errDoctorCheck
	}
	if err = h.protect.checkAncestors(canonicalInstallPath(h.paths.program)); err != nil {
		return err
	}
	if _, err = unix.Getxattr(canonicalInstallPath(h.paths.program), doctorQuarantine, nil); !errors.Is(err, unix.ENOATTR) {
		return errDoctorCheck
	}
	return nil
}

var doctorNestedGroups = map[string]bool{"everyone": true, "localaccounts": true, "_lpoperator": true}

func (h macDoctorHost) accounts(s *macDoctorState) error {
	d := h.directory()
	if err := d.verifyRecord(s.intent, s.intent.group()); err != nil {
		return errDoctorCheck
	}
	if err := d.verifyRecord(s.intent, s.intent.user()); err != nil {
		return errDoctorCheck
	}
	groups, err := h.idTool("-Gn", h.paths.account)
	if err != nil {
		return errDoctorCheck
	}
	for _, group := range strings.Fields(groups) {
		if group != h.paths.account && !doctorNestedGroups[group] && !strings.HasPrefix(group, "com.apple.sharepoint.group.") {
			return errDoctorCheck
		}
	}
	if err = h.noSudoRule(); err != nil {
		return err
	}
	person, err := d.lookupPerson(s.rec.Person)
	if err != nil || person.UID != s.meta.NodeUID || person.GID != s.meta.NodeGID || person.GID == s.intent.GID || person.Home != s.meta.NodeHome || person.GeneratedUID != s.witness.NodeGeneratedUID {
		return errDoctorCheck
	}
	return nil
}

func (h macDoctorHost) noSudoRule() error {
	text, err := h.sudoTool("-n", "-l", "-U", h.paths.account)
	var exit *toolExit
	if errors.As(err, &exit) {
		text, err = exit.out, nil
	}
	if err != nil || !strings.HasPrefix(text, "User "+h.paths.account+" is not allowed to run sudo on ") {
		return errDoctorCheck
	}
	return nil
}

func (h macDoctorHost) gateState(s *macDoctorState) error {
	if !strings.HasSuffix(h.paths.state, ".noindex") {
		return errDoctorCheck
	}
	state := canonicalInstallPath(h.paths.state)
	if err := h.protect.checkAncestors(state); err != nil {
		return err
	}
	if err := gateOwns(state, s.meta, unix.S_IFDIR, 0700); err != nil {
		return err
	}
	if err := h.noACL(state); err != nil {
		return err
	}
	fd, err := openDirectoryNoLinks(state)
	if err == nil {
		err = checkBackupExclusion(fd)
		_ = unix.Close(fd)
	}
	if err != nil {
		return errDoctorCheck
	}
	credential := filepath.Join(state, gateCredentialName)
	if err = unix.Lstat(credential, new(unix.Stat_t)); errors.Is(err, unix.ENOENT) {
		return errDoctorNotChecked
	}
	if err = gateOwns(credential, s.meta, unix.S_IFREG, 0600); err != nil {
		return err
	}
	return h.noACL(credential)
}

func gateOwns(path string, meta supervisorMetadata, kind uint32, mode uint32) error {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil || uint32(st.Mode)&unix.S_IFMT != kind || st.Uid != meta.GateUID || st.Gid != meta.GateGID || uint32(st.Mode)&07777 != mode ||
		(kind == unix.S_IFREG && (st.Nlink != 1 || st.Size == 0 || st.Size > gateRecordLimit)) {
		return errDoctorCheck
	}
	return nil
}
