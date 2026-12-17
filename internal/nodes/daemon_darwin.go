package nodes

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	minMacOSMajor     = 14
	waitAttempts      = 150
	pairWaitAttempts  = 450
	pairWaitBudget    = 90 * time.Second
	pairConfirmations = 2
	waitInterval      = 200 * time.Millisecond
	systemDomain      = "system"
	accountsNotice    = "Making the gate's account may ask you to let this terminal administer the computer."
)

var (
	errDaemonNeedsRoot     = errors.New("this needs root: run it with sudo")
	errDaemonNeedsTerminal = errors.New("this needs a terminal")
	errDaemonPlatform      = errors.New("this needs macOS 14 or later on Apple silicon")
	errDaemonPerson        = errors.New("say which account is the person's: run it with sudo from that account, or pass --user <login>")
	errDaemonDisabled      = errors.New("the node is switched off in System Settings, under Login Items and Extensions: switch it on, then run it again")
	errDaemonDowngrade     = errors.New("this program is older than the installed one, and a downgrade is refused")
	errDaemonNotRunning    = errors.New("the job does not run the installed program")
	errJobStillLoaded      = errors.New("a job is still loaded after it was told to stop")
	errDaemonStillRunning  = errors.New("the daemon's process is still running after its job was stopped")
	errUserModeInstalled   = errors.New("this account has a user-mode node (a service, a program or a credential): run taskto node uninstall as that account first, then install the protected node")
)

type daemonWait struct {
	attempts int
	interval time.Duration
	budget   time.Duration
	sleep    func(time.Duration)
}

func (w daemonWait) context() (context.Context, context.CancelFunc) {
	if w.budget <= 0 {
		return context.WithCancel(context.Background())
	}
	return context.WithTimeout(context.Background(), w.budget)
}

func (w daemonWait) pause(ctx context.Context) {
	pause := w.interval
	if deadline, ok := ctx.Deadline(); ok {
		pause = min(pause, max(time.Until(deadline), 0))
	}
	w.sleep(pause)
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
	commit         func(stagedProgram, []string) error
	programDigest  func() (string, bool, error)
	discard        func(stagedProgram)
	prepareState   func() error
	recordServices func(daemonRecord) daemonRecord
	createLog      func(claim bool) error
	present        func(path string) bool
	cleanStaging   func() error
	installed      func() (string, error)
	writeServices  func(daemonRecord) error
	removeServices func(daemonRecord) error
	removeState    func(daemonRecord) error
	removeAccounts func() error
	removeProgram  func(daemonRecord) error
	removeRecords  func(daemonRecord) error
	launchctl      toolFunc
	within         func(context.Context) toolFunc
	running        func(pid int) (string, error)
	identify       func(pid int) (nodeIdentity, error)
	ready          func() (readinessRecord, bool, error)
	wait           daemonWait
	pairWait       daemonWait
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

type jobShape struct {
	plist     string
	arguments []string
}

func (s *jobShape) matches(printed string) bool {
	if s == nil {
		return true
	}
	plist, ok := parseJobPlist(printed)
	if !ok || plist != s.plist {
		return false
	}
	arguments, ok := parseJobArguments(printed)
	return ok && slices.Equal(arguments, s.arguments)
}

func (h daemonHost) sessionShape() *jobShape {
	return &jobShape{plist: h.paths.sessionPlist, arguments: []string{h.paths.program, "node", "run"}}
}

func (h daemonHost) jobRuns(tool toolFunc, target, cdhash string, shape *jobShape) (int, error) {
	printed, there, err := tool.loaded(target)
	if err != nil || !there {
		return 0, err
	}
	pid, ok := systemJobProcess(printed)
	if !ok || !shape.matches(printed) {
		return 0, nil
	}
	got, err := h.running(pid)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", errDaemonNotRunning, err)
	}
	if got != cdhash {
		return 0, nil
	}
	return pid, nil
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

func (h daemonHost) daemonRuns(tool toolFunc, cdhash string) (int, error) {
	pid, err := h.jobRuns(tool, h.systemTarget(), cdhash, nil)
	if err != nil {
		return 0, fmt.Errorf("the daemon: %w", err)
	}
	if pid == 0 {
		return 0, fmt.Errorf("the daemon: %w", errDaemonNotRunning)
	}
	return pid, nil
}

func (h daemonHost) sessionRuns(tool toolFunc, rec daemonRecord, cdhash string) (int, error) {
	there, err := tool.domainExists(sessionDomain(rec.PersonUID))
	if err != nil || !there {
		return 0, err
	}
	pid, err := h.jobRuns(tool, h.sessionTarget(rec.PersonUID), cdhash, h.sessionShape())
	if err != nil {
		return 0, fmt.Errorf("the node in the session: %w", err)
	}
	if pid == 0 {
		return 0, fmt.Errorf("the node in the session: %w", errDaemonNotRunning)
	}
	return pid, nil
}

type stackProcesses struct{ daemon, node int }

func (h daemonHost) verifyStack(tool toolFunc, rec daemonRecord, cdhash string) (stackProcesses, error) {
	daemon, err := h.daemonRuns(tool, cdhash)
	if err != nil {
		return stackProcesses{}, err
	}
	node, err := h.sessionRuns(tool, rec, cdhash)
	if err != nil {
		return stackProcesses{}, err
	}
	again, err := h.daemonRuns(tool, cdhash)
	if err != nil {
		return stackProcesses{}, err
	}
	if again != daemon {
		return stackProcesses{}, fmt.Errorf("the daemon: %w", errDaemonNotRunning)
	}
	return stackProcesses{daemon: daemon, node: node}, nil
}

func (h daemonHost) readyFor(cdhash string, pids stackProcesses) error {
	ready, found, err := h.ready()
	if err != nil {
		return fmt.Errorf("%w: %w", errPairNotReady, err)
	}
	if !found || ready.CDHash != cdhash || int(ready.Node.PID) != pids.node || int(ready.Daemon.PID) != pids.daemon {
		return errPairNotReady
	}
	for _, recorded := range []nodeIdentity{ready.Node, ready.Daemon} {
		if now, err := h.identify(int(recorded.PID)); err != nil || now != recorded {
			return errors.Join(errPairNotReady, err)
		}
	}
	return nil
}

func (h daemonHost) pairReady(tool toolFunc, rec daemonRecord, cdhash string) error {
	pids, err := h.verifyStack(tool, rec, cdhash)
	if err != nil || pids.node == 0 {
		return err
	}
	return h.readyFor(cdhash, pids)
}

func (h daemonHost) ownProgram(rec *daemonRecord) error {
	have, found, err := h.programDigest()
	if err != nil {
		return err
	}
	if found && rec.UpdatingProgram != "" && have == rec.UpdatingProgram {
		rec.Program, rec.UpdatingProgram = have, ""
		return h.save(*rec)
	}
	return nil
}

func (h daemonHost) installedIs(cdhash string) error {
	got, err := h.installed()
	if err != nil {
		return err
	}
	if got != cdhash {
		return errDaemonNotRunning
	}
	return nil
}

func (h daemonHost) bootoutIfLoaded(target string) error {
	if _, there, err := h.launchctl.loaded(target); err != nil || !there {
		return err
	}
	_, err := h.launchctl("bootout", target)
	return err
}

func (h daemonHost) awaitPair(rec daemonRecord, cdhash string) error {
	ctx, cancel := h.pairWait.context()
	defer cancel()
	tool := h.launchctl
	if h.within != nil {
		tool = h.within(ctx)
	}
	last := errDaemonNotRunning
	steady := 0
	for range h.pairWait.attempts {
		if ctx.Err() != nil {
			break
		}
		if err := h.pairReady(tool, rec, cdhash); err == nil {
			if steady++; steady == pairConfirmations {
				return nil
			}
		} else {
			steady, last = 0, err
		}
		h.pairWait.pause(ctx)
	}
	if !errors.Is(last, errDaemonNotRunning) {
		last = fmt.Errorf("%w: %w", errDaemonNotRunning, last)
	}
	return last
}

func (h daemonHost) captureProcess(target string) (nodeIdentity, error) {
	printed, there, err := h.launchctl.loaded(target)
	if err != nil || !there {
		return nodeIdentity{}, err
	}
	pid, ok := systemJobProcess(printed)
	if !ok {
		return nodeIdentity{}, nil
	}
	captured, err := h.identify(pid)
	if processGone(err) {
		return nodeIdentity{}, nil
	}
	return captured, err
}

func (h daemonHost) awaitGone(captured nodeIdentity) error {
	if captured.PID == 0 {
		return nil
	}
	var last error
	for range h.wait.attempts {
		now, err := h.identify(int(captured.PID))
		switch {
		case err == nil && now != captured, processGone(err):
			return nil
		case err != nil:
			last = err
		}
		h.wait.sleep(h.wait.interval)
	}
	return errors.Join(errDaemonStillRunning, last)
}

func (h daemonHost) stopStack(rec daemonRecord) error {
	targets := []string{h.systemTarget(), h.sessionTarget(rec.PersonUID)}
	daemon, captureErr := h.captureProcess(h.systemTarget())
	failures := []error{captureErr, h.bootoutIfLoaded(h.systemTarget()), h.awaitGone(daemon), h.bootoutIfLoaded(h.sessionTarget(rec.PersonUID))}
	for _, target := range targets {
		if _, there, err := h.launchctl.loaded(target); err != nil {
			failures = append(failures, err)
		} else if there {
			failures = append(failures, errJobStillLoaded)
		}
	}
	return errors.Join(failures...)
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
	if err = h.cleanStaging(); err != nil {
		return err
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
		{"record the accounts for the supervisor", func() error {
			return h.makeOwned(&rec, &rec.Metadata, madeCreating, h.paths.metadata(), func(bool) error { return h.writeMetadata(accounts) })
		}},
		{"copy the program", func() error { return h.copyProgram(&rec) }},
		{"prepare the gate's state", func() error {
			return h.makeOwned(&rec, &rec.StateDir, madeCreating, h.paths.state, func(bool) error { return h.prepareState() })
		}},
		{"write the services", func() (err error) {
			rec = h.recordServices(rec)
			if err = h.save(rec); err != nil {
				return err
			}
			if err = h.makeOwned(&rec, &rec.Log, madeCreating, h.paths.log, h.createLog); err != nil {
				return err
			}
			if err = h.expectPath(&rec, &rec.Control, h.paths.control); err != nil {
				return err
			}
			if err = h.expectPath(&rec, &rec.GateRuntime, h.paths.gateRuntime); err != nil {
				return err
			}
			return h.writeServices(rec)
		}},
		{"load the daemon", func() error {
			err := h.loadDaemon(rec)
			if err != nil {
				err = errors.Join(err, h.bootoutIfLoaded(h.systemTarget()))
			}
			if rec.Control == madeExpected && h.present(h.paths.control) {
				rec.Control = madeMade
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

func (h daemonHost) expectPath(rec *daemonRecord, field *string, path string) error {
	if *field != "" || path == "" {
		return nil
	}
	if h.present(path) {
		return errUnrecorded
	}
	*field = madeExpected
	return h.save(*rec)
}

func (h daemonHost) makeOwned(rec *daemonRecord, field *string, pending, path string, create func(claimed bool) error) error {
	claimed := *field != ""
	if !claimed {
		if h.present(path) {
			return errUnrecorded
		}
		*field = pending
		if err := h.save(*rec); err != nil {
			return err
		}
	}
	if err := create(claimed); err != nil {
		if !claimed && errors.Is(err, errUnrecorded) {
			*field = ""
			err = errors.Join(err, h.save(*rec))
		}
		return err
	}
	if *field == madeMade {
		return nil
	}
	*field = madeMade
	return h.save(*rec)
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
	if err := h.ownProgram(rec); err != nil {
		return err
	}
	staged, err := h.stage()
	if err != nil {
		return err
	}
	rec.UpdatingProgram = staged.digest
	if err = h.save(*rec); err != nil {
		h.discard(staged)
		return err
	}
	if err = h.commit(staged, rec.ownedPrograms()); err != nil {
		h.discard(staged)
		return err
	}
	rec.CDHash, rec.Version = staged.cdhash, h.version
	rec.Program, rec.UpdatingProgram = staged.digest, ""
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
	if err = h.cleanStaging(); err != nil {
		return err
	}
	if err = h.ownProgram(&rec); err != nil {
		return err
	}
	staged, err := h.stage()
	if err != nil {
		return err
	}
	if staged.cdhash == rec.CDHash && rec.Updating == "" && rec.PriorServices == "" && rec.servicesAs(h.recordServices(rec)) &&
		h.installedIs(rec.CDHash) == nil && h.pairReady(h.launchctl, rec, rec.CDHash) == nil {
		h.discard(staged)
		_, err = fmt.Fprintln(h.out, "The installed program is already this one.")
		return err
	}
	rec.Updating, rec.UpdatingProgram = staged.cdhash, staged.digest
	if err = h.save(rec); err != nil {
		h.discard(staged)
		return err
	}
	err = h.commit(staged, rec.ownedPrograms())
	var replaced *programReplacedError
	if err != nil && !errors.As(err, &replaced) {
		h.discard(staged)
		return err
	}
	if err == nil {
		err = h.refreshServices(&rec)
	}
	if err == nil {
		err = h.restart(rec, staged.cdhash)
	}
	if err == nil {
		_, err = h.daemonRuns(h.launchctl, staged.cdhash)
	}
	if err != nil {
		return h.failUpdate(rec, err)
	}
	pending := rec
	rec.CDHash, rec.Updating, rec.Version = staged.cdhash, "", h.version
	rec.Program, rec.UpdatingProgram, rec.PriorServices = staged.digest, "", ""
	if err = h.save(rec); err != nil {
		return err
	}
	if err = h.awaitPair(rec, staged.cdhash); err != nil {
		return errors.Join(h.failUpdate(rec, err), h.save(pending))
	}
	return nil
}

func (h daemonHost) failUpdate(rec daemonRecord, cause error) error {
	stopErr := h.stopStack(rec)
	if stopErr == nil {
		_, _ = fmt.Fprintln(h.out, "The update failed and the node was stopped: run taskto node update again, or taskto node uninstall.")
	} else {
		_, _ = fmt.Fprintln(h.out, "The update failed and the node could not be confirmed stopped: check the jobs with launchctl, then run taskto node update again, or taskto node uninstall.")
	}
	return errors.Join(fmt.Errorf("the update could not be verified: %w", cause), stopErr)
}

func (h daemonHost) refreshServices(rec *daemonRecord) error {
	fresh := h.recordServices(*rec)
	if rec.servicesAs(fresh) && rec.PriorServices == "" {
		return nil
	}
	if fresh.PriorServices == "" {
		fresh.PriorServices = strings.Join([]string{rec.DaemonPlist, rec.SessionPlist, rec.NewsyslogFile}, ",")
	}
	if err := h.save(fresh); err != nil {
		return err
	}
	*rec = fresh
	return h.writeServices(fresh)
}

func (r daemonRecord) daemonPlistChanged() bool {
	return r.PriorServices != "" && r.priorServices()[0] != r.DaemonPlist
}

func (h daemonHost) restart(rec daemonRecord, cdhash string) error {
	if err := h.restartDaemon(rec.daemonPlistChanged()); err != nil {
		return fmt.Errorf("restart the daemon: %w", err)
	}
	if err := h.awaitProgram(h.systemTarget(), cdhash); err != nil {
		return fmt.Errorf("the daemon: %w", err)
	}
	if err := h.stopSession(rec); err != nil {
		return fmt.Errorf("the node in the session: %w", err)
	}
	return nil
}

func (h daemonHost) restartDaemon(reload bool) error {
	_, there, err := h.launchctl.loaded(h.systemTarget())
	if err != nil {
		return err
	}
	if there && reload {
		if err = h.bootoutIfLoaded(h.systemTarget()); err != nil {
			return err
		}
		there = false
	}
	if !there {
		_, err = h.launchctl("bootstrap", systemDomain, h.paths.daemonPlist)
		return err
	}
	_, err = h.launchctl("kickstart", "-k", h.systemTarget())
	return err
}

func (h daemonHost) stopSession(rec daemonRecord) error {
	if there, err := h.launchctl.domainExists(sessionDomain(rec.PersonUID)); err != nil || !there {
		return err
	}
	if err := h.bootoutIfLoaded(h.sessionTarget(rec.PersonUID)); err != nil {
		return err
	}
	if _, there, err := h.launchctl.loaded(h.sessionTarget(rec.PersonUID)); err != nil {
		return err
	} else if there {
		return errJobStillLoaded
	}
	return nil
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
	_ = h.cleanStaging()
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
		steps = append(steps, daemonStep{"remove the copy of the program", func() error { return h.removeProgram(rec) }})
	}
	steps = append(steps, daemonStep{"remove the install records", func() error { return h.removeRecords(rec) }})
	if err = runDaemonSteps(steps); err != nil {
		return err
	}
	_, err = fmt.Fprintln(h.out, "Removed the daemon, the gate's account and state, and the program. The node's own state in the person's Library folder was left: remove it by hand when it is not wanted.")
	return err
}

func (p daemonPaths) removeStateAndControl(r daemonRecord) error {
	return errors.Join(p.removeState(r), p.removeControl(r), p.removeGateRuntime(r))
}

var ownedRecordNames = []string{daemonRecordName, readinessName, stateLockName, daemonLockName}

func (p daemonPaths) removeRecordFiles(r daemonRecord) error {
	store := p.records()
	if err := p.removeMetadata(r); err != nil {
		return err
	}
	for _, name := range ownedRecordNames {
		if err := store.remove(name); err != nil {
			return err
		}
	}
	if err := p.removeStaging(); err != nil {
		return err
	}
	return p.removeInstallDirectories()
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
		commit:         func(s stagedProgram, owned []string) error { return paths.commitProgram(runCodesign, s, owned) },
		programDigest:  paths.installedProgramDigest,
		discard:        paths.discardProgram,
		prepareState:   paths.prepareState,
		recordServices: paths.recordServices,
		createLog:      paths.createLog,
		present:        presentOnDisk,
		cleanStaging:   paths.removeStaging,
		installed:      func() (string, error) { return paths.installedCDHash(runCodesign) },
		writeServices:  paths.writeServices,
		removeServices: paths.removeServices,
		removeState:    paths.removeStateAndControl,
		removeAccounts: func() error { return accounts(paths).uninstall() },
		removeProgram:  paths.removeProgram,
		removeRecords:  paths.removeRecordFiles,
		launchctl:      runLaunchctl,
		within:         launchctlWithin,
		running:        inspectRunningProgram,
		identify:       identifyProcess,
		ready:          paths.loadReadiness,
		wait:           daemonWait{attempts: waitAttempts, interval: waitInterval, sleep: time.Sleep},
		pairWait:       daemonWait{attempts: pairWaitAttempts, interval: waitInterval, budget: pairWaitBudget, sleep: time.Sleep},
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
