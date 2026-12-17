package nodes

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

type fakeDaemon struct {
	t            *testing.T
	calls        []string
	record       daemonRecord
	hasRecord    bool
	program      string
	staged       string
	jobs         map[string]int
	jobHash      map[int]string
	nextPID      int
	failAt       string
	stale        map[string]bool
	session      bool
	foreign      bool
	control      bool
	makesControl bool
	printFails   map[string]error

	removedControl bool
}

func newFakeDaemon(t *testing.T) (*fakeDaemon, daemonHost) {
	t.Helper()
	f := &fakeDaemon{t: t, jobs: map[string]int{}, jobHash: map[int]string{}, nextPID: 100, stale: map[string]bool{}, session: true}
	paths := daemonPaths{
		label: "ai.taskto.node", account: "_taskto-ci-unit", nodeDir: "/unit/node", copyDir: "/unit/node/libexec", program: "/unit/node/libexec/taskto",
		state: "/unit/node-gate.noindex", daemonPlist: "/unit/d.plist", sessionPlist: "/unit/s.plist", log: "/unit/log", newsyslog: "/unit/n.conf",
	}
	person := directoryPerson{Login: "person", Home: "/Users/person", UID: 501, GID: 20, GeneratedUID: "11111111-1111-4111-8111-111111111111"}
	h := daemonHost{
		paths:    paths,
		version:  "v1.2.0",
		root:     func() bool { return true },
		terminal: func() bool { return true },
		getenv:   func(string) string { return "" },
		platform: func() error { return f.step("platform") },
		sip:      func() error { return f.step("sip") },
		person:   func(string) (directoryPerson, error) { return person, f.step("person") },
		userMode: func(string) error { return f.step("usermode") },
		lock:     func(bool) (func(), error) { return func() { f.calls = append(f.calls, "unlock") }, f.step("lock") },
		load:     func() (daemonRecord, bool, error) { return f.record, f.hasRecord, f.step("load") },
		save: func(r daemonRecord) error {
			f.record, f.hasRecord = r, true
			return f.step("save")
		},
		unrecorded: func() bool { return f.foreign },
		makeAccounts: func(string) (installedAccounts, error) {
			return installedAccounts{GateUID: 399, GateGID: 399, Person: person}, f.step("accounts")
		},
		writeMetadata: func(installedAccounts) error { return f.step("metadata") },
		stage: func() (stagedProgram, error) {
			f.staged = fmt.Sprintf("%040d", len(f.calls))
			if f.program != "" && f.stale["same"] {
				f.staged = f.program
			}
			return stagedProgram{name: ".stage", cdhash: f.staged}, f.step("stage")
		},
		commit: func(s stagedProgram) error {
			f.program = s.cdhash
			if f.failAt == "commit-replaced" {
				f.failAt = ""
				f.calls = append(f.calls, "commit")
				return &programReplacedError{errors.New("the signature changed")}
			}
			return f.step("commit")
		},
		discard:        func(stagedProgram) { f.calls = append(f.calls, "discard") },
		prepareState:   func() error { return f.step("state") },
		recordServices: paths.recordServices,
		createLog:      func() error { return f.step("log") },
		controlPresent: func() bool { return f.control },
		writeServices: func() error {
			if f.record.DaemonPlist != sha256Hex(paths.daemonPlistBytes()) || f.record.SessionPlist != sha256Hex(paths.sessionPlistBytes()) || f.record.NewsyslogFile != sha256Hex(paths.newsyslogBytes()) {
				return errors.New("the files were written before their hashes were recorded")
			}
			return f.step("services")
		},
		removeServices: func(daemonRecord) error { return f.step("remove-services") },
		removeState:    func(r daemonRecord) error { f.removedControl = r.ControlMade; return f.step("remove-state") },
		removeAccounts: func() error { return f.step("remove-accounts") },
		removeProgram:  func() error { return f.step("remove-program") },
		removeRecords: func() error {
			f.record, f.hasRecord = daemonRecord{}, false
			return f.step("remove-records")
		},
		launchctl: f.launchctl,
		running: func(pid int) (string, error) {
			hash, ok := f.jobHash[pid]
			if !ok {
				return "", errors.New("no such process")
			}
			return hash, nil
		},
		wait: daemonWait{attempts: 3, sleep: func(interval time.Duration) {}},
		out:  io.Discard,
	}
	return f, h
}

func (f *fakeDaemon) step(name string) error {
	f.calls = append(f.calls, name)
	if f.failAt == name {
		f.failAt = ""
		return errors.New(name + " failed")
	}
	return nil
}

func (f *fakeDaemon) start(target string) {
	if target == "system/ai.taskto.node" && f.makesControl {
		f.control = true
	}
	f.nextPID++
	f.jobs[target] = f.nextPID
	f.jobHash[f.nextPID] = f.program
	if f.stale[target] {
		f.jobHash[f.nextPID] = "old"
	}
}

func (f *fakeDaemon) launchctl(args ...string) (string, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	verb := args[0]
	last := args[len(args)-1]
	switch verb {
	case "print":
		if err, ok := f.printFails[args[1]]; ok {
			return "", err
		}
		if args[1] == "gui/501" && !f.session {
			return "", &toolExit{code: 113}
		}
		if args[1] == "gui/501" {
			return "domain", nil
		}
		pid, ok := f.jobs[args[1]]
		if !ok {
			return "", &toolExit{code: 113}
		}
		return fmt.Sprintf("service = {\n\tstate = running\n\tpid = %d\n}\n", pid), nil
	case "print-disabled":
		if f.failAt == "disabled" {
			return "\t\"ai.taskto.node\" => disabled\n", nil
		}
		return "disabled services = {\n}\n", nil
	case "bootstrap":
		if f.failAt == "bootstrap-session" && strings.HasPrefix(args[1], "gui/") {
			f.failAt = ""
			return "", errors.New("bootstrap failed")
		}
		if f.failAt == "bootstrap" {
			f.failAt = ""
			return "", errors.New("bootstrap failed")
		}
		if strings.HasPrefix(args[1], "gui/") {
			f.start(args[1] + "/ai.taskto.node.session")
		} else if args[1] == "system" {
			f.start("system/ai.taskto.node")
		}
	case "bootout":
		delete(f.jobs, last)
	case "kickstart":
		if _, ok := f.jobs[last]; !ok {
			return "", errors.New("not loaded")
		}
		if args[1] == "-k" || strings.HasSuffix(last, ".session") {
			f.start(last)
		}
	}
	return "", nil
}

func TestInstallRunsEveryStepInOrderAndEndsWithTheDaemonRunningTheCopy(t *testing.T) {
	f, h := newFakeDaemon(t)
	if err := installDaemonOn(h, "person"); err != nil {
		t.Fatal(err)
	}
	var steps []string
	for _, call := range f.calls {
		if slices.Contains([]string{"platform", "sip", "lock", "accounts", "metadata", "stage", "commit", "state", "services", "bootstrap system /unit/d.plist", "unlock"}, call) {
			steps = append(steps, call)
		}
	}
	want := []string{"platform", "sip", "lock", "accounts", "metadata", "stage", "commit", "state", "services", "bootstrap system /unit/d.plist", "unlock"}
	if !slices.Equal(steps, want) {
		t.Fatalf("steps %v, want %v", steps, want)
	}
	if f.record.Phase != phaseLoaded || f.record.CDHash != f.program || f.record.Version != "v1.2.0" || f.record.Person != "person" || f.record.PersonUID != 501 {
		t.Fatalf("record %+v", f.record)
	}
	if pid := f.jobs["system/ai.taskto.node"]; pid == 0 || f.jobHash[pid] != f.program {
		t.Fatalf("the daemon does not run the copy: %v %v", f.jobs, f.jobHash)
	}
	if _, session := f.jobs["gui/501/ai.taskto.node.session"]; session {
		t.Fatal("the install started the node in the session, which is the supervisor's work")
	}
}

func TestASecondInstallIsRefusedAndChangesNothing(t *testing.T) {
	f, h := newFakeDaemon(t)
	if err := installDaemonOn(h, "person"); err != nil {
		t.Fatal(err)
	}
	before := len(f.calls)
	if err := installDaemonOn(h, "person"); !errors.Is(err, errAlreadyInstalled) {
		t.Fatalf("got %v", err)
	}
	for _, call := range f.calls[before:] {
		if slices.Contains([]string{"accounts", "metadata", "stage", "commit", "state", "services", "save"}, call) || strings.HasPrefix(call, "bootstrap") {
			t.Fatalf("a second install did %q", call)
		}
	}
}

func TestEveryInstallStepCanFailAndTheInstallRunsAgainToTheEnd(t *testing.T) {
	for _, failing := range []string{"accounts", "metadata", "stage", "commit", "state", "services", "bootstrap"} {
		t.Run(failing, func(t *testing.T) {
			f, h := newFakeDaemon(t)
			f.failAt = failing
			if err := installDaemonOn(h, "person"); err == nil || !strings.Contains(err.Error(), failing) {
				t.Fatalf("got %v", err)
			}
			if f.record.Phase == phaseLoaded {
				t.Fatal("a failed install is recorded as loaded")
			}
			if len(f.jobs) != 0 {
				t.Fatalf("a failed install left a job loaded: %v", f.jobs)
			}
			if err := installDaemonOn(h, "person"); err != nil {
				t.Fatalf("the second run: %v", err)
			}
			if f.record.Phase != phaseLoaded || f.jobs["system/ai.taskto.node"] == 0 {
				t.Fatalf("record %+v jobs %v", f.record, f.jobs)
			}
		})
	}
}

func TestAnInstallRefusesWhatNoRecordDescribes(t *testing.T) {
	f, h := newFakeDaemon(t)
	f.foreign = true
	if err := installDaemonOn(h, "person"); !errors.Is(err, errUnrecorded) {
		t.Fatalf("a foreign file: %v", err)
	}
	f.foreign = false
	f.jobs["system/ai.taskto.node"] = 7
	if err := installDaemonOn(h, "person"); !errors.Is(err, errUnrecorded) {
		t.Fatalf("a foreign job: %v", err)
	}
	if f.hasRecord || slices.Contains(f.calls, "accounts") {
		t.Fatalf("a refused install changed something: %v", f.calls)
	}
}

func TestAnInstallOfAnotherPersonThatStoppedHalfWayIsRefused(t *testing.T) {
	f, h := newFakeDaemon(t)
	f.record, f.hasRecord = daemonRecord{InstallID: strings.Repeat("a", 32), Phase: phaseFiles, Label: "ai.taskto.node", Person: "someone", PersonUID: 502}, true
	if err := installDaemonOn(h, "person"); err == nil || slices.Contains(f.calls, "accounts") {
		t.Fatalf("got %v", err)
	}
}

func TestSystemIntegrityProtectionOffRefusesInstallAndUpdateBeforeAnyChange(t *testing.T) {
	f, h := newFakeDaemon(t)
	h.sip = func() error { f.calls = append(f.calls, "sip"); return ErrHandoffPolicy }
	if err := installDaemonOn(h, "person"); !errors.Is(err, ErrHandoffPolicy) {
		t.Fatalf("install: %v", err)
	}
	if err := updateDaemonOn(h); !errors.Is(err, ErrHandoffPolicy) {
		t.Fatalf("update: %v", err)
	}
	for _, call := range f.calls {
		if call != "platform" && call != "sip" {
			t.Fatalf("a refused run did %q", call)
		}
	}
}

func TestInstallNeedsRootATerminalAndASupportedMac(t *testing.T) {
	_, h := newFakeDaemon(t)
	h.root = func() bool { return false }
	if err := installDaemonOn(h, "person"); !errors.Is(err, errDaemonNeedsRoot) {
		t.Fatal(err)
	}
	h.root, h.terminal = func() bool { return true }, func() bool { return false }
	if err := installDaemonOn(h, "person"); !errors.Is(err, errDaemonNeedsTerminal) {
		t.Fatal(err)
	}
	h.terminal, h.platform = func() bool { return true }, func() error { return errDaemonPlatform }
	if err := installDaemonOn(h, "person"); !errors.Is(err, errDaemonPlatform) {
		t.Fatal(err)
	}
}

func TestTheMacIsMacOS14OrLaterOnAppleSilicon(t *testing.T) {
	for _, c := range []struct {
		arch, version string
		ok            bool
	}{
		{"arm64", "14.0", true}, {"arm64", "15.7.1", true}, {"arm64", "26.3", true}, {"arm64", "13.6", false},
		{"amd64", "15.0", false}, {"arm64", "", false}, {"arm64", "abc", false},
	} {
		if err := checkMacOS(c.arch, c.version); (err == nil) != c.ok {
			t.Errorf("%+v: %v", c, err)
		}
	}
}

func TestThePersonIsTheLoginNamedOrTheOneWhoRanSudo(t *testing.T) {
	_, h := newFakeDaemon(t)
	h.getenv = func(string) string { return "runner" }
	if got, err := h.loginOf(""); err != nil || got != "runner" {
		t.Fatalf("%q %v", got, err)
	}
	for _, bad := range []string{"root", "_taskto-node", "a b", "../x", "12"} {
		if _, err := h.loginOf(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	h.getenv = func(string) string { return "" }
	if _, err := h.loginOf(""); !errors.Is(err, errDaemonPerson) {
		t.Fatal(err)
	}
}

func TestADisabledBackgroundItemIsSaidAndNotLoaded(t *testing.T) {
	f, h := newFakeDaemon(t)
	f.failAt = "disabled"
	if err := installDaemonOn(h, "person"); !errors.Is(err, errDaemonDisabled) {
		t.Fatalf("got %v", err)
	}
	if len(f.jobs) != 0 {
		t.Fatal("a disabled item was loaded")
	}
}

func installedFake(t *testing.T) (*fakeDaemon, daemonHost) {
	t.Helper()
	f, h := newFakeDaemon(t)
	if err := installDaemonOn(h, "person"); err != nil {
		t.Fatal(err)
	}
	f.start("gui/501/ai.taskto.node.session")
	f.calls = nil
	return f, h
}

func TestUpdateRestartsTheDaemonAndTheNodeAndSucceedsOnlyWhenBothRunTheNewProgram(t *testing.T) {
	f, h := installedFake(t)
	old := f.program
	if err := updateDaemonOn(h); err != nil {
		t.Fatal(err)
	}
	if f.program == old || f.record.CDHash != f.program || f.record.Updating != "" {
		t.Fatalf("program %q record %+v", f.program, f.record)
	}
	for _, target := range []string{"system/ai.taskto.node", "gui/501/ai.taskto.node.session"} {
		if pid := f.jobs[target]; pid == 0 || f.jobHash[pid] != f.program {
			t.Fatalf("%s does not run the new program: %v", target, f.jobHash)
		}
	}
	daemon := slices.Index(f.calls, "kickstart -k system/ai.taskto.node")
	session := slices.Index(f.calls, "bootstrap gui/501 /unit/s.plist")
	if daemon < 0 || session < daemon {
		t.Fatalf("order %v", f.calls)
	}
}

func TestUpdateIsAnErrorWhenTheSecondRestartFailsAndStopsTheStack(t *testing.T) {
	f, h := installedFake(t)
	f.failAt = "bootstrap-session"
	err := updateDaemonOn(h)
	if err == nil || !strings.Contains(err.Error(), "the node in the session") {
		t.Fatalf("got %v", err)
	}
	if len(f.jobs) != 0 {
		t.Fatalf("the stack was not stopped: %v", f.jobs)
	}
	if f.record.Updating == "" || f.record.CDHash == f.program {
		t.Fatalf("the failed update is recorded as done: %+v", f.record)
	}
	if err = updateDaemonOn(h); err != nil {
		t.Fatalf("the update run again: %v", err)
	}
	for _, target := range []string{"system/ai.taskto.node", "gui/501/ai.taskto.node.session"} {
		if pid := f.jobs[target]; pid == 0 || f.jobHash[pid] != f.program {
			t.Fatalf("%s does not run the new program: %v", target, f.jobHash)
		}
	}
	if f.record.Updating != "" || f.record.CDHash != f.program {
		t.Fatalf("record %+v", f.record)
	}
}

func TestUpdateIsAnErrorWhenTheNodeKeepsRunningTheOldProgram(t *testing.T) {
	f, h := installedFake(t)
	f.stale["gui/501/ai.taskto.node.session"] = true
	err := updateDaemonOn(h)
	if !errors.Is(err, errDaemonNotRunning) {
		t.Fatalf("got %v", err)
	}
	if len(f.jobs) != 0 {
		t.Fatalf("the stack was not stopped: %v", f.jobs)
	}
}

func TestUpdateIsAnErrorWhenTheDaemonKeepsRunningTheOldProgram(t *testing.T) {
	f, h := installedFake(t)
	f.stale["system/ai.taskto.node"] = true
	if err := updateDaemonOn(h); !errors.Is(err, errDaemonNotRunning) {
		t.Fatalf("got %v", err)
	}
	if slices.Contains(f.calls, "bootstrap gui/501 /unit/s.plist") {
		t.Fatal("the node was restarted after the daemon failed")
	}
}

func TestUpdateWithNoSessionRestartsOnlyTheDaemon(t *testing.T) {
	f, h := installedFake(t)
	f.session = false
	delete(f.jobs, "gui/501/ai.taskto.node.session")
	if err := updateDaemonOn(h); err != nil {
		t.Fatal(err)
	}
	for _, call := range f.calls {
		if strings.HasPrefix(call, "bootstrap gui") {
			t.Fatalf("a session job was started with no session: %v", f.calls)
		}
	}
}

func TestUpdateOfTheSameProgramRestartsNothing(t *testing.T) {
	f, h := installedFake(t)
	f.stale["same"] = true
	if err := updateDaemonOn(h); err != nil {
		t.Fatal(err)
	}
	for _, call := range f.calls {
		if strings.HasPrefix(call, "kickstart") || strings.HasPrefix(call, "bootstrap") {
			t.Fatalf("the same program restarted %q", call)
		}
	}
	if !slices.Contains(f.calls, "discard") {
		t.Fatal("the staged copy was kept")
	}
}

func TestUpdateRefusesADowngradeAndAnUninstalledNode(t *testing.T) {
	f, h := installedFake(t)
	h.version = "v1.1.9"
	staged := len(f.calls)
	if err := updateDaemonOn(h); !errors.Is(err, errDaemonDowngrade) {
		t.Fatalf("got %v", err)
	}
	if slices.Contains(f.calls[staged:], "stage") {
		t.Fatal("a downgrade staged a program")
	}
	f.record, f.hasRecord = daemonRecord{}, false
	if err := updateDaemonOn(h); !errors.Is(err, errNotInstalled) {
		t.Fatalf("got %v", err)
	}
}

func TestReleaseVersionsCompareByNumberAndLetDevelopmentBuildsThrough(t *testing.T) {
	for _, c := range []struct {
		have, next string
		ok         bool
	}{
		{"v1.2.0", "v1.2.1", true}, {"v1.2.0", "v1.2.0", true}, {"v1.2.0", "v1.1.9", false}, {"v1.10.0", "v1.9.0", false},
		{"v2.0.0", "v1.99.99", false}, {"dev", "v1.0.0", true}, {"v1.0.0", "dev", true}, {"1.0.0", "v1.0.0", true}, {"v1.01.0", "v1.0.0", true},
	} {
		if err := refuseDowngrade(c.have, c.next); (err == nil) != c.ok {
			t.Errorf("%+v: %v", c, err)
		}
	}
}

func TestUninstallRunsEveryStepInOrderAndTwiceIsFine(t *testing.T) {
	f, h := installedFake(t)
	if err := uninstallDaemonOn(h); err != nil {
		t.Fatal(err)
	}
	var steps []string
	for _, call := range f.calls {
		if strings.HasPrefix(call, "remove-") || strings.HasPrefix(call, "bootout") {
			steps = append(steps, call)
		}
	}
	want := []string{"bootout gui/501/ai.taskto.node.session", "bootout system/ai.taskto.node", "remove-services", "remove-state", "remove-accounts", "remove-program", "remove-records"}
	if !slices.Equal(steps, want) {
		t.Fatalf("steps %v, want %v", steps, want)
	}
	if len(f.jobs) != 0 || f.hasRecord {
		t.Fatalf("jobs %v record %v", f.jobs, f.hasRecord)
	}
	f.calls = nil
	if err := uninstallDaemonOn(h); err != nil {
		t.Fatalf("the second run: %v", err)
	}
	for _, call := range f.calls {
		if strings.HasPrefix(call, "remove-services") || strings.HasPrefix(call, "remove-program") || strings.HasPrefix(call, "bootout") {
			t.Fatalf("the second run removed %q", call)
		}
	}
}

func TestUninstallThatStoppedHalfWayRunsAgainFromTheRecord(t *testing.T) {
	for _, failing := range []string{"remove-services", "remove-state", "remove-accounts", "remove-program", "remove-records"} {
		t.Run(failing, func(t *testing.T) {
			f, h := installedFake(t)
			f.failAt = failing
			if err := uninstallDaemonOn(h); err == nil || !strings.Contains(err.Error(), failing) {
				t.Fatalf("got %v", err)
			}
			if err := uninstallDaemonOn(h); err != nil {
				t.Fatalf("the second run: %v", err)
			}
			if f.hasRecord || len(f.jobs) != 0 {
				t.Fatalf("record %v jobs %v", f.hasRecord, f.jobs)
			}
		})
	}
}

func TestUninstallWithNoDaemonRecordRemovesOnlyTheAccountsAndRecords(t *testing.T) {
	f, h := newFakeDaemon(t)
	if err := uninstallDaemonOn(h); err != nil {
		t.Fatal(err)
	}
	for _, call := range f.calls {
		if call == "remove-services" || call == "remove-state" || call == "remove-program" || strings.HasPrefix(call, "bootout") {
			t.Fatalf("an unrecorded install had %q removed", call)
		}
	}
	if !slices.Contains(f.calls, "remove-accounts") || !slices.Contains(f.calls, "remove-records") {
		t.Fatalf("calls %v", f.calls)
	}
}

func TestUninstallNeedsRootAndATerminal(t *testing.T) {
	_, h := newFakeDaemon(t)
	h.root = func() bool { return false }
	if err := uninstallDaemonOn(h); !errors.Is(err, errDaemonNeedsRoot) {
		t.Fatal(err)
	}
	h.root, h.terminal = func() bool { return true }, func() bool { return false }
	if err := uninstallDaemonOn(h); !errors.Is(err, errDaemonNeedsTerminal) {
		t.Fatal(err)
	}
}

func TestTheLogAndTheControlDirectoryAreRecordedOnlyOnceInstallMadeThem(t *testing.T) {
	f, h := newFakeDaemon(t)
	f.makesControl = true
	f.failAt = "accounts"
	if err := installDaemonOn(h, "person"); err == nil {
		t.Fatal("the install did not fail")
	}
	if f.record.LogMade || f.record.ControlMade || !f.hasRecord {
		t.Fatalf("an install that made nothing recorded %+v", f.record)
	}
	f.failAt = "services"
	if err := installDaemonOn(h, "person"); err == nil {
		t.Fatal("the install did not fail")
	}
	if !f.record.LogMade || f.record.ControlMade {
		t.Fatalf("after the log: %+v", f.record)
	}
	if err := installDaemonOn(h, "person"); err != nil {
		t.Fatal(err)
	}
	if !f.record.LogMade || !f.record.ControlMade || f.record.Phase != phaseLoaded {
		t.Fatalf("after the load: %+v", f.record)
	}
	logs := 0
	for _, call := range f.calls {
		if call == "log" {
			logs++
		}
	}
	if logs != 1 {
		t.Fatalf("the log was created %d times", logs)
	}
}

func TestAFailedLogCreationIsNotRecordedAsMade(t *testing.T) {
	f, h := newFakeDaemon(t)
	f.failAt = "log"
	if err := installDaemonOn(h, "person"); err == nil {
		t.Fatal("the install did not fail")
	}
	if f.record.LogMade {
		t.Fatalf("a log that was not made is recorded: %+v", f.record)
	}
}

func TestAControlDirectoryThatWasThereBeforeTheLoadIsNotRecordedAsMadeByTheInstall(t *testing.T) {
	f, h := newFakeDaemon(t)
	f.makesControl = true
	f.control = true
	if err := installDaemonOn(h, "person"); err != nil {
		t.Fatal(err)
	}
	if f.record.ControlMade {
		t.Fatalf("a directory that was already there is recorded as made: %+v", f.record)
	}
}

func TestUninstallHandsTheRecordToTheRemovalOfTheStateAndControl(t *testing.T) {
	f, h := newFakeDaemon(t)
	f.makesControl = true
	if err := installDaemonOn(h, "person"); err != nil {
		t.Fatal(err)
	}
	if err := uninstallDaemonOn(h); err != nil {
		t.Fatal(err)
	}
	if !f.removedControl {
		t.Fatal("the removal was not told that install made the control directory")
	}
	f2, h2 := newFakeDaemon(t)
	f2.failAt = "state"
	if err := installDaemonOn(h2, "person"); err == nil {
		t.Fatal("the install did not fail")
	}
	f2.removedControl = true
	if err := uninstallDaemonOn(h2); err != nil {
		t.Fatal(err)
	}
	if f2.removedControl {
		t.Fatal("an install that never made the control directory was allowed to remove it")
	}
}

func TestAnUpdateIsAnErrorWhenLaunchctlCannotSayWhetherTheSessionDomainExists(t *testing.T) {
	for name, failure := range map[string]error{
		"killed by the time limit": &toolExit{code: -1},
		"another status":           &toolExit{code: 1},
		"not started":              errors.New("fork failed"),
	} {
		t.Run(name, func(t *testing.T) {
			f, h := installedFake(t)
			f.printFails = map[string]error{"gui/501": failure}
			if err := updateDaemonOn(h); err == nil {
				t.Fatal("an update that could not read the session was a success")
			}
			if f.record.Updating == "" {
				t.Fatalf("the update was recorded as done: %+v", f.record)
			}
		})
	}
}

func TestAnUpdateIsAnErrorWhenLaunchctlCannotSayWhetherTheSessionNodeIsLoaded(t *testing.T) {
	f, h := installedFake(t)
	f.printFails = map[string]error{"gui/501/ai.taskto.node.session": &toolExit{code: -1}}
	if err := updateDaemonOn(h); err == nil {
		t.Fatal("an update that could not read the node's job was a success")
	}
	if f.record.Updating == "" {
		t.Fatalf("the update was recorded as done: %+v", f.record)
	}
}

func TestAnUpdateWhoseProgramFailsItsChecksAfterTheRenameStopsTheStack(t *testing.T) {
	f, h := installedFake(t)
	f.failAt = "commit-replaced"
	err := updateDaemonOn(h)
	var replaced *programReplacedError
	if !errors.As(err, &replaced) {
		t.Fatalf("got %v", err)
	}
	if len(f.jobs) != 0 {
		t.Fatalf("the old jobs keep running with an unverified program: %v", f.jobs)
	}
	for _, call := range f.calls {
		if strings.HasPrefix(call, "kickstart") || strings.HasPrefix(call, "bootstrap") {
			t.Fatalf("the update restarted a job after its program failed the checks: %q", call)
		}
	}
	if f.record.Updating == "" || f.record.CDHash == f.program {
		t.Fatalf("the failed update is recorded as done: %+v", f.record)
	}
	if err = updateDaemonOn(h); err != nil {
		t.Fatalf("the update run again: %v", err)
	}
}

func TestAnUpdateThatFailsBeforeTheRenameLeavesTheJobsRunning(t *testing.T) {
	f, h := installedFake(t)
	f.failAt = "commit"
	if err := updateDaemonOn(h); err == nil {
		t.Fatal("the update did not fail")
	}
	if len(f.jobs) != 2 {
		t.Fatalf("the jobs were stopped for a program that was never replaced: %v", f.jobs)
	}
}
