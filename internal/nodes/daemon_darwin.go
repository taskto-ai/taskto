package nodes

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	minMacOSMajor  = 14
	waitAttempts   = 150
	waitInterval   = 200 * time.Millisecond
	systemDomain   = "system"
	accountsNotice = "Making the gate's account may ask you to let this terminal administer the computer."
)

var (
	errDaemonNeedsRoot     = errors.New("this needs root: run it with sudo")
	errDaemonNeedsTerminal = errors.New("this needs a terminal")
	errDaemonPlatform      = errors.New("this needs macOS 14 or later on Apple silicon")
	errDaemonPerson        = errors.New("say which account is the person's: run it with sudo from that account, or pass --user <login>")
	errDaemonDisabled      = errors.New("the node is switched off in System Settings, under Login Items and Extensions: switch it on, then run it again")
	errDaemonDowngrade     = errors.New("this program is older than the installed one, and a downgrade is refused")
	errDaemonNotRunning    = errors.New("the job does not run the installed program")
	errUserModeInstalled   = errors.New("this account has a user-mode node (a service, a program or a credential): run taskto node uninstall as that account first, then install the protected node")
)

type daemonWait struct {
	attempts int
	interval time.Duration
	sleep    func(time.Duration)
}

type daemonHost struct {
	paths          daemonPaths
	version        string
	root           func() bool
	terminal       func() bool
	getenv         func(string) string
	platform       func() error
	sip            func() error
	person         func(login string) (directoryPerson, error)
	userMode       func(home string) error
	lock           func(create bool) (func(), error)
	load           func() (daemonRecord, bool, error)
	save           func(daemonRecord) error
	unrecorded     func() bool
	makeAccounts   func(login string) (installedAccounts, error)
	writeMetadata  func(installedAccounts) error
	stage          func() (stagedProgram, error)
	commit         func(stagedProgram) error
	discard        func(stagedProgram)
	prepareState   func() error
	recordServices func(daemonRecord) daemonRecord
	createLog      func() error
	controlPresent func() bool
	writeServices  func() error
	removeServices func(daemonRecord) error
	removeState    func(daemonRecord) error
	removeAccounts func() error
	removeProgram  func() error
	removeRecords  func() error
	launchctl      toolFunc
	running        func(pid int) (string, error)
	wait           daemonWait
	out            io.Writer
}

func (h daemonHost) systemTarget() string { return systemDomain + "/" + h.paths.label }

func sessionDomain(uid uint32) string { return "gui/" + strconv.FormatUint(uint64(uid), 10) }

func (h daemonHost) sessionTarget(uid uint32) string {
	return sessionDomain(uid) + "/" + h.paths.sessionLabel()
}

func (h daemonHost) preflight() error {
	if !h.root() {
		return errDaemonNeedsRoot
	}
	if !h.terminal() {
		return errDaemonNeedsTerminal
	}
	if err := h.platform(); err != nil {
		return err
	}
	return h.sip()
}

func checkMacOS(arch, version string) error {
	major, _, _ := strings.Cut(version, ".")
	if n, err := strconv.Atoi(major); arch != "arm64" || err != nil || n < minMacOSMajor {
		return errDaemonPlatform
	}
	return nil
}

func checkProductionMacOS() error {
	version, err := unix.Sysctl("kern.osproductversion")
	if err != nil {
		return errDaemonPlatform
	}
	return checkMacOS(runtime.GOARCH, version)
}

func (h daemonHost) loginOf(login string) (string, error) {
	if login == "" {
		login = h.getenv("SUDO_USER")
	}
	if login == "" || login == "root" || !validWitnessLogin(login) {
		return "", errDaemonPerson
	}
	return login, nil
}

func (h daemonHost) awaitProgram(target, cdhash string) error {
	last := errDaemonNotRunning
	for range h.wait.attempts {
		printed, there, err := h.launchctl.loaded(target)
		if err != nil {
			return err
		}
		if pid, ok := systemJobProcess(printed); there && ok {
			got, err := h.running(pid)
			if err == nil && got == cdhash {
				return nil
			}
			last = errDaemonNotRunning
			if err != nil {
				last = fmt.Errorf("%w: %w", errDaemonNotRunning, err)
			}
		}
		h.wait.sleep(h.wait.interval)
	}
	return last
}

func (h daemonHost) bootoutIfLoaded(target string) error {
	if _, there, err := h.launchctl.loaded(target); err != nil || !there {
		return err
	}
	_, err := h.launchctl("bootout", target)
	return err
}

func (h daemonHost) stopStack(rec daemonRecord) error {
	return errors.Join(h.bootoutIfLoaded(h.sessionTarget(rec.PersonUID)), h.bootoutIfLoaded(h.systemTarget()))
}

func (h daemonHost) loadDaemon(rec daemonRecord) error {
	disabled, err := h.launchctl.disabled(systemDomain, h.paths.label)
	if err != nil {
		return err
	}
	if disabled {
		return errDaemonDisabled
	}
	if _, there, err := h.launchctl.loaded(h.systemTarget()); err != nil {
		return err
	} else if !there {
		if _, err = h.launchctl("bootstrap", systemDomain, h.paths.daemonPlist); err != nil {
			return err
		}
	}
	return h.awaitProgram(h.systemTarget(), rec.CDHash)
}

func installDaemonOn(h daemonHost, login string) error {
	if err := h.preflight(); err != nil {
		return err
	}
	login, err := h.loginOf(login)
	if err != nil {
		return err
	}
	person, err := h.person(login)
	if err != nil {
		return err
	}
	if person.UID == 0 {
		return errDaemonPerson
	}
	if err = h.userMode(person.Home); err != nil {
		return err
	}
	unlock, err := h.lock(false)
	if errors.Is(err, unix.ENOENT) {
		if err = h.refuseUnrecorded(); err != nil {
			return err
		}
		unlock, err = h.lock(true)
	}
	if err != nil {
		return err
	}
	defer unlock()
	rec, found, err := h.load()
	if err != nil {
		return err
	}
	if found && rec.Phase == phaseLoaded {
		return errAlreadyInstalled
	}
	if found && rec.PersonUID != person.UID {
		return errors.New("an earlier install for another account stopped: run taskto node uninstall first")
	}
	if !found {
		if err = h.refuseUnrecorded(); err != nil {
			return err
		}
		if rec, err = newDaemonRecord(h.paths.label, person); err != nil {
			return err
		}
		if err = h.save(rec); err != nil {
			return err
		}
	}
	var accounts installedAccounts
	return runDaemonSteps([]daemonStep{
		{"make the gate's account", func() (err error) {
			if _, err = fmt.Fprintln(h.out, accountsNotice); err == nil {
				accounts, err = h.makeAccounts(login)
			}
			return err
		}},
		{"record the accounts for the supervisor", func() error { return h.writeMetadata(accounts) }},
		{"copy the program", func() error { return h.copyProgram(&rec) }},
		{"prepare the gate's state", h.prepareState},
		{"write the services", func() (err error) {
			rec = h.recordServices(rec)
			if err = h.save(rec); err != nil {
				return err
			}
			if !rec.LogMade {
				if err = h.createLog(); err != nil {
					return err
				}
				rec.LogMade = true
				if err = h.save(rec); err != nil {
					return err
				}
			}
			return h.writeServices()
		}},
		{"load the daemon", func() error {
			controlIsOurs := !rec.ControlMade && !h.controlPresent()
			err := h.loadDaemon(rec)
			if err != nil {
				err = errors.Join(err, h.bootoutIfLoaded(h.systemTarget()))
			}
			if controlIsOurs && h.controlPresent() {
				rec.ControlMade = true
				err = errors.Join(err, h.save(rec))
			}
			if err != nil {
				return err
			}
			rec.Phase = phaseLoaded
			return h.save(rec)
		}},
	})
}

func (h daemonHost) refuseUnrecorded() error {
	if h.unrecorded() {
		return errUnrecorded
	}
	if _, there, err := h.launchctl.loaded(h.systemTarget()); err != nil || there {
		return errors.Join(errUnrecorded, err)
	}
	return nil
}

func (h daemonHost) copyProgram(rec *daemonRecord) error {
	staged, err := h.stage()
	if err != nil {
		return err
	}
	if err = h.commit(staged); err != nil {
		h.discard(staged)
		return err
	}
	rec.CDHash, rec.Version = staged.cdhash, h.version
	return h.save(*rec)
}

type releaseVersion [3]int

func parseReleaseVersion(text string) (releaseVersion, bool) {
	var v releaseVersion
	parts := strings.Split(strings.TrimPrefix(text, "v"), ".")
	if len(parts) != len(v) {
		return v, false
	}
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 || strconv.Itoa(n) != part {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

func refuseDowngrade(installed, next string) error {
	have, haveOK := parseReleaseVersion(installed)
	want, wantOK := parseReleaseVersion(next)
	if !haveOK || !wantOK {
		return nil
	}
	for i := range have {
		if want[i] != have[i] {
			if want[i] < have[i] {
				return errDaemonDowngrade
			}
			return nil
		}
	}
	return nil
}

func updateDaemonOn(h daemonHost) error {
	if err := h.preflight(); err != nil {
		return err
	}
	unlock, err := h.lock(false)
	if errors.Is(err, unix.ENOENT) {
		return errNotInstalled
	}
	if err != nil {
		return err
	}
	defer unlock()
	rec, found, err := h.load()
	if err != nil {
		return err
	}
	if !found || rec.Phase != phaseLoaded {
		return errNotInstalled
	}
	if err = refuseDowngrade(rec.Version, h.version); err != nil {
		return err
	}
	staged, err := h.stage()
	if err != nil {
		return err
	}
	if staged.cdhash == rec.CDHash && rec.Updating == "" {
		h.discard(staged)
		_, err = fmt.Fprintln(h.out, "The installed program is already this one.")
		return err
	}
	rec.Updating = staged.cdhash
	if err = h.save(rec); err != nil {
		h.discard(staged)
		return err
	}
	err = h.commit(staged)
	var replaced *programReplacedError
	if err != nil && !errors.As(err, &replaced) {
		h.discard(staged)
		return err
	}
	if err == nil {
		err = h.restart(rec, staged.cdhash)
	}
	if err != nil {
		err = errors.Join(fmt.Errorf("the update could not be verified: %w", err), h.stopStack(rec))
		_, _ = fmt.Fprintln(h.out, "The update failed and the node was stopped: run taskto node update again, or taskto node uninstall.")
		return err
	}
	rec.CDHash, rec.Updating, rec.Version = staged.cdhash, "", h.version
	return h.save(rec)
}

func (h daemonHost) restart(rec daemonRecord, cdhash string) error {
	if err := h.restartDaemon(); err != nil {
		return fmt.Errorf("restart the daemon: %w", err)
	}
	if err := h.awaitProgram(h.systemTarget(), cdhash); err != nil {
		return fmt.Errorf("the daemon: %w", err)
	}
	if err := h.restartSession(rec, cdhash); err != nil {
		return fmt.Errorf("the node in the session: %w", err)
	}
	return nil
}

func (h daemonHost) restartDaemon() error {
	if _, there, err := h.launchctl.loaded(h.systemTarget()); err != nil {
		return err
	} else if !there {
		_, err = h.launchctl("bootstrap", systemDomain, h.paths.daemonPlist)
		return err
	}
	_, err := h.launchctl("kickstart", "-k", h.systemTarget())
	return err
}

func (h daemonHost) restartSession(rec daemonRecord, cdhash string) error {
	domain, target := sessionDomain(rec.PersonUID), h.sessionTarget(rec.PersonUID)
	if there, err := h.launchctl.domainExists(domain); err != nil || !there {
		return err
	}
	if err := h.bootoutIfLoaded(target); err != nil {
		return err
	}
	if _, err := h.launchctl("bootstrap", domain, h.paths.sessionPlist); err != nil {
		return err
	}
	if _, err := h.launchctl("kickstart", target); err != nil {
		return err
	}
	return h.awaitProgram(target, cdhash)
}

func uninstallDaemonOn(h daemonHost) error {
	if !h.root() {
		return errDaemonNeedsRoot
	}
	if !h.terminal() {
		return errDaemonNeedsTerminal
	}
	unlock, err := h.lock(false)
	if errors.Is(err, unix.ENOENT) {
		_, err = fmt.Fprintln(h.out, "Nothing is installed.")
		return err
	}
	if err != nil {
		return err
	}
	defer unlock()
	rec, found, err := h.load()
	if err != nil {
		return err
	}
	var steps []daemonStep
	if found {
		steps = append(steps,
			daemonStep{"stop the daemon and the node", func() error { return h.stopStack(rec) }},
			daemonStep{"remove the services", func() error { return h.removeServices(rec) }},
			daemonStep{"remove the gate's state and the control socket", func() error { return h.removeState(rec) }},
		)
	}
	steps = append(steps, daemonStep{"remove the gate's account", h.removeAccounts})
	if found {
		steps = append(steps, daemonStep{"remove the copy of the program", h.removeProgram})
	}
	steps = append(steps, daemonStep{"remove the install records", h.removeRecords})
	if err = runDaemonSteps(steps); err != nil {
		return err
	}
	_, err = fmt.Fprintln(h.out, "Removed the daemon, the gate's account and state, and the program. The node's own state in the person's Library folder was left: remove it by hand when it is not wanted.")
	return err
}

func (p daemonPaths) removeStateAndControl(r daemonRecord) error {
	return errors.Join(removeTree(p.state), p.removeControl(r))
}

func (p daemonPaths) removeRecordFiles() error {
	store := p.records()
	for _, name := range []string{filepath.Base(supervisorMetadataPath), daemonRecordName, stateLockName, daemonLockName} {
		if err := store.remove(name); err != nil {
			return err
		}
	}
	p.removeInstallDirectories()
	return nil
}

func userModeInstalled(home string) error {
	backend := launchdBackend{}
	unit, program := home, home
	for _, step := range backend.unitSteps() {
		unit = filepath.Join(unit, step.name)
	}
	for _, step := range backend.programSteps() {
		program = filepath.Join(program, step.name)
	}
	for _, path := range []string{
		filepath.Join(unit, backend.unitName()),
		filepath.Join(program, userProgramName),
		filepath.Join(nodeStatePath(home), gateCredentialName),
	} {
		if _, err := os.Lstat(path); err == nil {
			return errUserModeInstalled
		}
	}
	return nil
}

func newDaemonHost(paths daemonPaths, version string, out io.Writer) daemonHost {
	accounts := func(p daemonPaths) directoryAccounts {
		return directoryAccounts{
			run:     runDscl,
			holding: runDsclHolding,
			dir:     p.nodeDir,
			account: p.account,
			beforeRemoval: func(uid uint32) error {
				return noFilesOfUID(p.state, uid)
			},
		}
	}
	return daemonHost{
		paths:        paths,
		version:      version,
		root:         func() bool { return unix.Getuid() == 0 && unix.Geteuid() == 0 },
		terminal:     func() bool { return isTerminal(0) && isTerminal(1) },
		getenv:       os.Getenv,
		platform:     checkProductionMacOS,
		sip:          readSystemIntegrityProtection,
		person:       func(login string) (directoryPerson, error) { return accounts(paths).lookupPerson(login) },
		userMode:     userModeInstalled,
		lock:         paths.lock,
		load:         paths.loadRecord,
		save:         paths.saveRecord,
		unrecorded:   paths.anythingUnrecorded,
		makeAccounts: func(login string) (installedAccounts, error) { return accounts(paths).install(login) },
		writeMetadata: func(a installedAccounts) error {
			return provisionSupervisorMetadataAt(paths.metadata(), supervisorMetadata{a.GateUID, a.GateGID, a.Person.UID, a.Person.GID, a.Person.Home})
		},
		stage: func() (stagedProgram, error) {
			src, err := openProtectedRunningProgram()
			if err != nil {
				return stagedProgram{}, err
			}
			defer func() { _ = src.Close() }()
			return paths.stageProgram(runCodesign, src)
		},
		commit:         func(s stagedProgram) error { return paths.commitProgram(runCodesign, s) },
		discard:        paths.discardProgram,
		prepareState:   paths.prepareState,
		recordServices: paths.recordServices,
		createLog:      paths.createLog,
		controlPresent: paths.controlPresent,
		writeServices:  paths.writeServices,
		removeServices: paths.removeServices,
		removeState:    paths.removeStateAndControl,
		removeAccounts: func() error { return accounts(paths).uninstall() },
		removeProgram:  paths.removeProgram,
		removeRecords:  paths.removeRecordFiles,
		launchctl:      runLaunchctl,
		running:        inspectRunningProgram,
		wait:           daemonWait{attempts: waitAttempts, interval: waitInterval, sleep: time.Sleep},
		out:            out,
	}
}

func Install(login, version string) error {
	return installDaemonOn(newDaemonHost(productionDaemonPaths(), version, os.Stdout), login)
}

func Uninstall() error {
	return uninstallDaemonOn(newDaemonHost(productionDaemonPaths(), "", os.Stdout))
}

func Update(version string) error {
	return updateDaemonOn(newDaemonHost(productionDaemonPaths(), version, os.Stdout))
}

type daemonStep struct {
	name string
	run  func() error
}

func runDaemonSteps(steps []daemonStep) error {
	for _, step := range steps {
		if err := step.run(); err != nil {
			return fmt.Errorf("%s: %w", step.name, err)
		}
	}
	return nil
}
