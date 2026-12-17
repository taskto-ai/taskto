package nodes

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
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
	file         string
	staged       string
	jobs         map[string]int
	jobHash      map[int]string
	nextPID      int
	failAt       string
	stale        map[string]bool
	session      bool
	foreign      bool
	exists       map[string]bool
	makesControl bool
	printFails   map[string]error
	stageAs      string
	afterSession func()
	afterRestart func()
	keepLoaded   map[string]bool
	kicked       map[string]bool
	probes       map[string]int
	onProbe      func(target string, n int)
	atCommit     daemonRecord

	logClaims []bool
	removed   daemonRecord

	removedProgram daemonRecord
	atMaking       map[string]string
	failSave       func(daemonRecord) bool

	paths         daemonPaths
	jobPlist      map[string]string
	pendingNode   bool
	pendingProbes int
	nodeAfter     int
	jobVerb       map[string]string
	lingering     map[string]bool
	nodeNever     bool
	atNodeStart   daemonRecord

	ready         *readinessRecord
	noReady       bool
	readyErr      error
	epoch         map[int]int
	printFailOnce map[string]error
}

func (f *fakeDaemon) identity(pid int) nodeIdentity {
	return nodeIdentity{PID: int32(pid & math.MaxInt32), Start: fmt.Sprintf("%d.%06d", 1000+pid, f.epoch[pid]+1), Version: 1}
}

func (f *fakeDaemon) writeReady(node int) {
	f.ready = &readinessRecord{CDHash: f.jobHash[node], Node: f.identity(node), Daemon: f.identity(f.jobs[daemonJob])}
}

func (f *fakeDaemon) control() bool { return f.exists["/unit/control"] }

func newFakeDaemon(t *testing.T) (*fakeDaemon, daemonHost) {
	t.Helper()
	f := &fakeDaemon{t: t, jobs: map[string]int{}, jobHash: map[int]string{}, nextPID: 100, stale: map[string]bool{}, epoch: map[int]int{}, exists: map[string]bool{}, atMaking: map[string]string{}, kicked: map[string]bool{}, probes: map[string]int{}, session: true}
	paths := daemonPaths{
		label: "ai.taskto.node", account: "_taskto-ci-unit", nodeDir: "/unit/node", copyDir: "/unit/node/libexec", program: "/unit/node/libexec/taskto",
		state: "/unit/node-gate.noindex", control: "/unit/control", gateRuntime: "/unit/gate", daemonPlist: "/unit/d.plist", sessionPlist: "/unit/s.plist", log: "/unit/log", newsyslog: "/unit/n.conf",
	}
	f.paths = paths
	f.jobPlist, f.jobVerb, f.lingering = map[string]string{}, map[string]string{}, map[string]bool{}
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
			if f.failSave != nil && f.failSave(r) {
				return errors.New("save failed")
			}
			if f.hasRecord && f.record.Updating != "" && r.Updating == "" && f.session {
				f.pendingNode, f.pendingProbes = true, 0
			}
			f.record, f.hasRecord = r, true
			return f.step("save")
		},
		unrecorded:   func() bool { return f.foreign },
		present:      func(path string) bool { return f.exists[path] },
		cleanStaging: func() error { return f.step("staging") },
		installed:    func() (string, error) { return f.program, f.step("installed") },
		makeAccounts: func(string) (installedAccounts, error) {
			return installedAccounts{GateUID: 399, GateGID: 399, Person: person}, f.step("accounts")
		},
		writeMetadata: func(installedAccounts) error {
			f.atMaking["metadata"] = f.record.Metadata
			f.exists[paths.metadata()] = true
			return f.step("metadata")
		},
		stage: func() (stagedProgram, error) {
			f.staged = fmt.Sprintf("%040d", len(f.calls))
			if f.program != "" && f.stale["same"] {
				f.staged = f.program
			}
			if f.stageAs != "" {
				f.staged = f.stageAs
			}
			return stagedProgram{name: ".stage", cdhash: f.staged, digest: sha256Hex([]byte(f.staged))}, f.step("stage")
		},
		programDigest: func() (string, bool, error) { return f.file, f.file != "", nil },
		commit: func(s stagedProgram, owned []string) error {
			if f.file != "" && !slices.Contains(owned, f.file) {
				f.calls = append(f.calls, "commit-refused")
				return errUnrecorded
			}
			f.atCommit = f.record
			f.program, f.file = s.cdhash, s.digest
			if f.failAt == "commit-replaced" {
				f.failAt = ""
				f.calls = append(f.calls, "commit")
				return &programReplacedError{errors.New("the signature changed")}
			}
			return f.step("commit")
		},
		discard: func(stagedProgram) { f.calls = append(f.calls, "discard") },
		prepareState: func() error {
			f.atMaking["state"] = f.record.StateDir
			f.exists[paths.state] = true
			return f.step("state")
		},
		recordServices: paths.recordServices,
		createLog: func(claim bool) error {
			f.atMaking["log"] = f.record.Log
			f.exists[paths.log] = true
			f.logClaims = append(f.logClaims, claim)
			return f.step("log")
		},
		writeServices: func(daemonRecord) error {
			if f.record.DaemonPlist != sha256Hex(paths.daemonPlistBytes()) || f.record.SessionPlist != sha256Hex(paths.sessionPlistBytes()) || f.record.NewsyslogFile != sha256Hex(paths.newsyslogBytes()) {
				return errors.New("the files were written before their hashes were recorded")
			}
			f.atMaking["control"] = f.record.Control
			f.atMaking["gate"] = f.record.GateRuntime
			return f.step("services")
		},
		removeServices: func(daemonRecord) error { return f.step("remove-services") },
		removeState:    func(r daemonRecord) error { f.removed = r; return f.step("remove-state") },
		removeAccounts: func() error { return f.step("remove-accounts") },
		removeProgram:  func(r daemonRecord) error { f.removedProgram = r; return f.step("remove-program") },
		removeRecords: func(daemonRecord) error {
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
		identify: func(pid int) (nodeIdentity, error) {
			if _, ok := f.jobHash[pid]; !ok {
				return nodeIdentity{}, fmt.Errorf("%w: %d", errNoProcess, pid)
			}
			return f.identity(pid), nil
		},
		ready: func() (readinessRecord, bool, error) {
			if f.readyErr != nil || f.ready == nil {
				return readinessRecord{}, false, f.readyErr
			}
			return *f.ready, true, nil
		},
		wait:     daemonWait{attempts: 3, sleep: func(interval time.Duration) {}},
		pairWait: daemonWait{attempts: 3, sleep: func(interval time.Duration) {}},
		out:      io.Discard,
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
		f.exists["/unit/control"] = true
	}
	f.nextPID++
	f.jobs[target] = f.nextPID
	f.jobHash[f.nextPID] = f.program
	if f.stale[target] {
		f.jobHash[f.nextPID] = "old"
	}
	if strings.HasSuffix(target, ".session") && !f.noReady {
		f.writeReady(f.nextPID)
	}
}

func (f *fakeDaemon) launchctl(args ...string) (string, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	verb := args[0]
	last := args[len(args)-1]
	switch verb {
	case "print":
		f.probes[args[1]]++
		if f.onProbe != nil {
			defer f.onProbe(args[1], f.probes[args[1]])
		}
		if err, ok := f.printFails[args[1]]; ok {
			return "", err
		}
		if err, ok := f.printFailOnce[args[1]]; ok {
			delete(f.printFailOnce, args[1])
			return "", err
		}
		if args[1] == "gui/501" && !f.session {
			return "", &toolExit{code: 113}
		}
		if args[1] == "gui/501" {
			return "domain", nil
		}
		started := false
		if f.pendingNode && f.session && strings.HasSuffix(args[1], ".session") {
			if f.pendingProbes >= f.nodeAfter && !f.nodeNever {
				f.pendingNode = false
				started = true
				f.atNodeStart = f.record
				f.start(args[1])
				if f.afterSession != nil {
					f.afterSession()
				}
			} else {
				f.pendingProbes++
			}
		}
		pid, ok := f.jobs[args[1]]
		if !ok {
			return "", &toolExit{code: 113}
		}
		plist, verb := f.paths.daemonPlist, "supervise"
		if strings.HasSuffix(args[1], ".session") {
			plist, verb = f.paths.sessionPlist, "run"
		}
		if other, ok := f.jobPlist[args[1]]; ok {
			plist = other
		}
		if other, ok := f.jobVerb[args[1]]; ok {
			verb = other
		}
		printed := fmt.Sprintf("service = {\n\tpath = %s\n\tstate = running\n\targuments = {\n\t\t%s\n\t\tnode\n\t\t%s\n\t}\n\tpid = %d\n}\n", plist, f.paths.program, verb, pid)
		if f.kicked[args[1]] && f.afterRestart != nil && strings.HasSuffix(args[1], ".session") {
			hook := f.afterRestart
			f.afterRestart = nil
			hook()
		}
		if started {
			f.kicked[args[1]] = true
		}
		return printed, nil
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
			if f.afterSession != nil {
				f.afterSession()
			}
		} else if args[1] == "system" {
			f.start("system/ai.taskto.node")
		}
	case "bootout":
		f.ready = nil
		if !f.keepLoaded[last] {
			if !f.lingering[last] {
				delete(f.jobHash, f.jobs[last])
			}
			delete(f.jobs, last)
		}
	case "kickstart":
		if _, ok := f.jobs[last]; !ok {
			return "", errors.New("not loaded")
		}
		if args[1] == "-k" || strings.HasSuffix(last, ".session") {
			f.start(last)
			f.kicked[last] = true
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
	f.probes = map[string]int{}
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
	session := slices.Index(f.calls, "bootout gui/501/ai.taskto.node.session")
	if daemon < 0 || session < daemon {
		t.Fatalf("order %v", f.calls)
	}
	for _, call := range f.calls {
		if strings.HasPrefix(call, "bootstrap gui") || strings.HasPrefix(call, "kickstart gui") {
			t.Fatalf("the update started the node itself, which is the supervisor's work: %q", call)
		}
	}
	if f.atNodeStart.Updating != "" || f.atNodeStart.CDHash != f.program {
		t.Fatalf("the supervisor could start the node while the record said the update was not done: %+v", f.atNodeStart)
	}
}

func TestUpdateIsAnErrorWhenNoBoundNodeComesUpInTheBoundAndStopsTheStack(t *testing.T) {
	f, h := installedFake(t)
	f.nodeNever = true
	err := updateDaemonOn(h)
	if err == nil || !strings.Contains(err.Error(), "the update could not be verified") {
		t.Fatalf("got %v", err)
	}
	if probes := f.probes["gui/501/ai.taskto.node.session"]; probes < h.pairWait.attempts {
		t.Fatalf("the update gave up after %d probes of the node", probes)
	}
	if len(f.jobs) != 0 {
		t.Fatalf("the stack was not stopped: %v", f.jobs)
	}
	if f.record.Updating == "" || f.record.CDHash == f.program {
		t.Fatalf("the failed update is recorded as done: %+v", f.record)
	}
	f.nodeNever = false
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

func TestUpdateOfTheSameProgramRestartsAnyJobThatIsNotRunningIt(t *testing.T) {
	for name, damage := range map[string]func(f *fakeDaemon){
		"the daemon is stopped":       func(f *fakeDaemon) { delete(f.jobs, "system/ai.taskto.node") },
		"the node is stopped":         func(f *fakeDaemon) { delete(f.jobs, "gui/501/ai.taskto.node.session") },
		"the daemon runs another one": func(f *fakeDaemon) { f.jobHash[f.jobs["system/ai.taskto.node"]] = "old" },
		"the node runs another one":   func(f *fakeDaemon) { f.jobHash[f.jobs["gui/501/ai.taskto.node.session"]] = "old" },
		"the installed copy is not the recorded one": func(f *fakeDaemon) {
			f.stageAs, f.program = f.record.CDHash, "replaced"
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, h := installedFake(t)
			f.stale["same"] = true
			want := f.program
			damage(f)
			if f.stageAs != "" {
				want = f.stageAs
			} else {
				f.stageAs = f.program
			}
			if err := updateDaemonOn(h); err != nil {
				t.Fatal(err)
			}
			if slices.Contains(f.calls, "discard") && !slices.Contains(f.calls, "commit") {
				t.Fatalf("the update reported success without restarting: %v", f.calls)
			}
			if f.program != want {
				t.Fatalf("the installed copy is %q, want %q", f.program, want)
			}
			for _, target := range []string{"system/ai.taskto.node", "gui/501/ai.taskto.node.session"} {
				if pid := f.jobs[target]; pid == 0 || f.jobHash[pid] != want {
					t.Fatalf("%s does not run the program: %v %v", target, f.jobs, f.jobHash)
				}
			}
		})
	}
}

func TestUpdateOfTheSameProgramWithNoSessionNeedsOnlyTheDaemonRunningIt(t *testing.T) {
	f, h := installedFake(t)
	f.stale["same"] = true
	f.session = false
	delete(f.jobs, "gui/501/ai.taskto.node.session")
	if err := updateDaemonOn(h); err != nil {
		t.Fatal(err)
	}
	for _, call := range f.calls {
		if strings.HasPrefix(call, "kickstart") || strings.HasPrefix(call, "bootstrap") {
			t.Fatalf("a daemon that runs the program was restarted: %q", call)
		}
	}
}

func TestUpdateIsAnErrorWhenTheDaemonStopsBeforeTheUpdateIsRecordedDone(t *testing.T) {
	f, h := installedFake(t)
	f.afterSession = func() { delete(f.jobs, "system/ai.taskto.node") }
	err := updateDaemonOn(h)
	if !errors.Is(err, errDaemonNotRunning) {
		t.Fatalf("got %v", err)
	}
	if f.record.Updating == "" || f.record.CDHash == f.program {
		t.Fatalf("the failed update is recorded as done: %+v", f.record)
	}
	if len(f.jobs) != 0 {
		t.Fatalf("the stack was not stopped: %v", f.jobs)
	}
	f.afterSession = nil
	if err = updateDaemonOn(h); err != nil {
		t.Fatalf("the update run again: %v", err)
	}
	if f.record.Updating != "" || f.record.CDHash != f.program {
		t.Fatalf("record %+v", f.record)
	}
}

func TestUpdateIsAnErrorWhenTheNodeStopsBeforeTheUpdateIsRecordedDone(t *testing.T) {
	f, h := installedFake(t)
	session := "gui/501/ai.taskto.node.session"
	f.onProbe = func(target string, _ int) {
		if _, running := f.jobs[target]; target == session && running && f.kicked[target] {
			delete(f.jobs, target)
		}
	}
	if err := updateDaemonOn(h); !errors.Is(err, errDaemonNotRunning) {
		t.Fatalf("got %v", err)
	}
	if f.record.Updating == "" {
		t.Fatalf("the failed update is recorded as done: %+v", f.record)
	}
}

func TestAnUpdateThatCannotConfirmTheJobsStoppedSaysSo(t *testing.T) {
	f, h := installedFake(t)
	var out bytes.Buffer
	h.out = &out
	f.nodeNever = true
	f.keepLoaded = map[string]bool{"system/ai.taskto.node": true}
	err := updateDaemonOn(h)
	if !errors.Is(err, errJobStillLoaded) {
		t.Fatalf("got %v", err)
	}
	if !strings.Contains(out.String(), "could not be confirmed stopped") || strings.Contains(out.String(), "was stopped") {
		t.Fatalf("the message %q", out.String())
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
	want := []string{"bootout system/ai.taskto.node", "bootout gui/501/ai.taskto.node.session", "remove-services", "remove-state", "remove-accounts", "remove-program", "remove-records"}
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

func TestEveryPathTheInstallMakesIsRecordedAsIntendedBeforeAnythingCanMakeIt(t *testing.T) {
	f, h := newFakeDaemon(t)
	f.makesControl = true
	if err := installDaemonOn(h, "person"); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"metadata": madeCreating, "state": madeCreating, "log": madeCreating, "control": madeExpected, "gate": madeExpected}
	if !maps.Equal(f.atMaking, want) {
		t.Fatalf("the record when each path could first be made: %v, want %v", f.atMaking, want)
	}
	if f.record.Log != madeMade || f.record.Control != madeMade || f.record.StateDir != madeMade || f.record.Metadata != madeMade || f.record.Phase != phaseLoaded {
		t.Fatalf("after the load: %+v", f.record)
	}
	if f.record.GateRuntime != madeExpected {
		t.Fatalf("the gate's runtime directory is made by the supervisor when it first starts a node, so it stays expected: %+v", f.record)
	}
}

func TestAnInstallThatStoppedBeforeMakingAnythingRecordsNothingOfTheseAsMade(t *testing.T) {
	f, h := newFakeDaemon(t)
	f.makesControl = true
	f.failAt = "accounts"
	if err := installDaemonOn(h, "person"); err == nil {
		t.Fatal("the install did not fail")
	}
	if rec := f.record; rec.Log != "" || rec.Control != "" || rec.StateDir != "" || rec.Metadata != "" || !f.hasRecord {
		t.Fatalf("an install that made nothing recorded %+v", rec)
	}
}

func TestAPathMadeJustBeforeTheRecordSaysSoIsClaimedByTheNextRunAndRemovedByTheUninstall(t *testing.T) {
	for _, c := range []struct {
		name, failAt string
		field        func(daemonRecord) string
	}{
		{"metadata", "metadata", func(r daemonRecord) string { return r.Metadata }},
		{"state", "state", func(r daemonRecord) string { return r.StateDir }},
		{"log", "log", func(r daemonRecord) string { return r.Log }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, h := newFakeDaemon(t)
			f.failAt = c.failAt
			if err := installDaemonOn(h, "person"); err == nil {
				t.Fatal("the install did not fail")
			}
			if c.field(f.record) != madeCreating {
				t.Fatalf("the interrupted record %+v", f.record)
			}
			if err := installDaemonOn(h, "person"); err != nil {
				t.Fatalf("the second run did not take the path it had recorded: %v", err)
			}
			if c.field(f.record) != madeMade {
				t.Fatalf("after the second run %+v", f.record)
			}
			if c.name == "log" && !slices.Equal(f.logClaims, []bool{false, true}) {
				t.Fatalf("log claims %v", f.logClaims)
			}
		})
	}
}

func TestAControlDirectoryTheDaemonMadeBeforeTheRecordSaidSoIsClaimedAndRemoved(t *testing.T) {
	f, h := newFakeDaemon(t)
	f.makesControl = true
	f.failSave = func(r daemonRecord) bool { return r.Control == madeMade }
	if err := installDaemonOn(h, "person"); err == nil {
		t.Fatal("the install did not fail")
	}
	if f.record.Control != madeExpected || !f.control() {
		t.Fatalf("record %+v, control %v", f.record, f.control())
	}
	f.failSave = nil
	if err := uninstallDaemonOn(h); err != nil {
		t.Fatal(err)
	}
	if f.removed.Control != madeExpected {
		t.Fatalf("the removal was given %+v", f.removed)
	}
	f2, h2 := newFakeDaemon(t)
	f2.makesControl = true
	f2.failSave = func(r daemonRecord) bool { return r.Control == madeMade }
	if err := installDaemonOn(h2, "person"); err == nil {
		t.Fatal("the install did not fail")
	}
	f2.failSave = nil
	f2.stale["same"] = true
	if err := installDaemonOn(h2, "person"); err != nil {
		t.Fatalf("the second run did not take the control directory it had expected: %v", err)
	}
	if f2.record.Control != madeMade {
		t.Fatalf("record %+v", f2.record)
	}
}

func TestAPathNoRecordedIntentNamesIsRefusedAndNeverGivenToTheRemoval(t *testing.T) {
	for _, c := range []struct {
		name string
		path string
		made func(daemonRecord) string
	}{
		{"metadata", "/unit/node/supervisor.json", func(r daemonRecord) string { return r.Metadata }},
		{"state", "/unit/node-gate.noindex", func(r daemonRecord) string { return r.StateDir }},
		{"log", "/unit/log", func(r daemonRecord) string { return r.Log }},
		{"control", "/unit/control", func(r daemonRecord) string { return r.Control }},
		{"gate runtime", "/unit/gate", func(r daemonRecord) string { return r.GateRuntime }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, h := newFakeDaemon(t)
			f.failAt = "accounts"
			if err := installDaemonOn(h, "person"); err == nil {
				t.Fatal("the install did not fail")
			}
			f.exists[c.path] = true
			if err := installDaemonOn(h, "person"); !errors.Is(err, errUnrecorded) {
				t.Fatalf("a path no record names: %v", err)
			}
			if c.made(f.record) != "" {
				t.Fatalf("the record claims a path that was there before: %+v", f.record)
			}
			if c.name == "log" && slices.Contains(f.calls, "log") {
				t.Fatal("the log was created over a path that was there")
			}
			if err := uninstallDaemonOn(h); err != nil {
				t.Fatal(err)
			}
			if c.made(f.removed) != "" {
				t.Fatalf("the removal was told it may remove %s: %+v", c.name, f.removed)
			}
		})
	}
}

func TestALogThatAPathAppearedAtBetweenTheCheckAndTheCreateIsNotLeftRecordedAsMade(t *testing.T) {
	f, h := newFakeDaemon(t)
	run := h.createLog
	h.createLog = func(claim bool) error {
		if !claim {
			return errUnrecorded
		}
		return run(claim)
	}
	if err := installDaemonOn(h, "person"); !errors.Is(err, errUnrecorded) {
		t.Fatalf("got %v", err)
	}
	if f.record.Log != "" {
		t.Fatalf("a log that was not made is recorded: %+v", f.record)
	}
}

func TestInstallAndUpdateClearTheStagingFilesOfAnEarlierCrashBeforeAnythingElse(t *testing.T) {
	f, h := newFakeDaemon(t)
	f.failAt = "staging"
	if err := installDaemonOn(h, "person"); err == nil || slices.Contains(f.calls, "accounts") {
		t.Fatalf("install: %v %v", err, f.calls)
	}
	f, h = installedFake(t)
	f.failAt = "staging"
	if err := updateDaemonOn(h); err == nil || slices.Contains(f.calls, "stage") {
		t.Fatalf("update: %v %v", err, f.calls)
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
	if f.removed.Control != madeMade || f.removed.StateDir != madeMade || f.removed.GateRuntime != madeExpected {
		t.Fatalf("the removal was not told what the install made: %+v", f.removed)
	}
	f2, h2 := newFakeDaemon(t)
	f2.failAt = "state"
	if err := installDaemonOn(h2, "person"); err == nil {
		t.Fatal("the install did not fail")
	}
	f2.removed = daemonRecord{Control: madeMade}
	if err := uninstallDaemonOn(h2); err != nil {
		t.Fatal(err)
	}
	if f2.removed.Control != "" || f2.removed.StateDir != madeCreating {
		t.Fatalf("an install that never made the control directory was allowed to remove it: %+v", f2.removed)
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

const (
	daemonJob  = "system/ai.taskto.node"
	sessionJob = "gui/501/ai.taskto.node.session"
)

func TestAnUpdateIsAnErrorWhenTheDaemonExitsWhileTheSessionDomainIsProbed(t *testing.T) {
	f, h := installedFake(t)
	f.onProbe = func(target string, n int) {
		if target == "gui/501" && n == 2 {
			delete(f.jobs, daemonJob)
		}
	}
	if err := updateDaemonOn(h); !errors.Is(err, errDaemonNotRunning) {
		t.Fatalf("got %v", err)
	}
	if f.record.Updating == "" || f.record.CDHash == f.program {
		t.Fatalf("an update that left the daemon down is recorded as done: %+v", f.record)
	}
	if len(f.jobs) != 0 {
		t.Fatalf("the stack was not stopped: %v", f.jobs)
	}
}

func TestAnUpdateIsAnErrorWhenTheDaemonExitsWhileTheSessionJobIsProbed(t *testing.T) {
	dry, dryHost := installedFake(t)
	if err := updateDaemonOn(dryHost); err != nil {
		t.Fatal(err)
	}
	last := dry.probes[sessionJob]
	f, h := installedFake(t)
	f.onProbe = func(target string, n int) {
		if target == sessionJob && n == last {
			delete(f.jobs, daemonJob)
		}
	}
	if err := updateDaemonOn(h); !errors.Is(err, errDaemonNotRunning) {
		t.Fatalf("got %v", err)
	}
	if f.record.Updating == "" || f.record.CDHash == f.program {
		t.Fatalf("an update that left the daemon down is recorded as done: %+v", f.record)
	}
}

func TestTheSameProgramIsNotReportedAsAlreadyInstalledWhenTheDaemonExitsDuringTheChecks(t *testing.T) {
	for name, probe := range map[string]func(target string, n int) bool{
		"the session domain": func(target string, n int) bool { return target == "gui/501" && n == 1 },
		"the session job":    func(target string, n int) bool { return target == sessionJob && n == 1 },
	} {
		t.Run(name, func(t *testing.T) {
			f, h := installedFake(t)
			f.stale["same"] = true
			var out bytes.Buffer
			h.out = &out
			armed := true
			f.onProbe = func(target string, n int) {
				if armed && probe(target, n) {
					armed = false
					delete(f.jobs, daemonJob)
				}
			}
			if err := updateDaemonOn(h); err != nil {
				t.Fatal(err)
			}
			if armed {
				t.Fatal("the daemon was never stopped")
			}
			if strings.Contains(out.String(), "already") || !slices.Contains(f.calls, "commit") {
				t.Fatalf("reported %q, calls %v", out.String(), f.calls)
			}
			if pid := f.jobs[daemonJob]; pid == 0 || f.jobHash[pid] != f.program {
				t.Fatalf("the daemon does not run the program: %v %v", f.jobs, f.jobHash)
			}
		})
	}
}

func TestTheProgramsHashIsRecordedBeforeItIsPublishedAndAsTheInstalledOneAfter(t *testing.T) {
	f, h := newFakeDaemon(t)
	if err := installDaemonOn(h, "person"); err != nil {
		t.Fatal(err)
	}
	want := sha256Hex([]byte(f.program))
	if f.atCommit.UpdatingProgram != want || f.atCommit.Program != "" {
		t.Fatalf("the record at the publish: %+v", f.atCommit)
	}
	if f.record.Program != want || f.record.UpdatingProgram != "" {
		t.Fatalf("the record after: %+v", f.record)
	}
	f.stageAs = strings.Repeat("ab", 20)
	if err := updateDaemonOn(h); err != nil {
		t.Fatal(err)
	}
	next := sha256Hex([]byte(f.program))
	if f.atCommit.UpdatingProgram != next || f.atCommit.Program != want || f.record.Program != next || f.record.UpdatingProgram != "" {
		t.Fatalf("at the update's publish %+v, after %+v", f.atCommit, f.record)
	}
}

func TestAProgramAtTheDestinationThatNoRecordedHashMatchesIsRefusedByInstallAndUpdateAndKept(t *testing.T) {
	f, h := newFakeDaemon(t)
	f.file = sha256Hex([]byte("somebody else's"))
	f.program = "foreign"
	err := installDaemonOn(h, "person")
	if !errors.Is(err, errUnrecorded) || f.file != sha256Hex([]byte("somebody else's")) || f.program != "foreign" {
		t.Fatalf("the install: %v %q %q", err, f.file, f.program)
	}
	if f.record.Phase == phaseLoaded {
		t.Fatal("a refused install is recorded as done")
	}

	f, h = installedFake(t)
	f.file = sha256Hex([]byte("replaced by somebody"))
	if err = updateDaemonOn(h); !errors.Is(err, errUnrecorded) || f.file != sha256Hex([]byte("replaced by somebody")) {
		t.Fatalf("the update: %v", err)
	}
}

func TestAnInstallThatCrashedAfterPublishingTheProgramRunsAgainWithoutRefusingItsOwnFile(t *testing.T) {
	f, h := newFakeDaemon(t)
	f.failSave = func(r daemonRecord) bool {
		if r.Program != "" && r.CDHash != "" && f.failAt == "" && !slices.Contains(f.calls, "crashed") {
			f.calls = append(f.calls, "crashed")
			return true
		}
		return false
	}
	if err := installDaemonOn(h, "person"); err == nil {
		t.Fatal("the crash did not stop the install")
	}
	if f.record.Program != "" || f.record.UpdatingProgram != f.file {
		t.Fatalf("the record after the crash %+v, file %s", f.record, f.file)
	}
	f.failSave = nil
	f.stageAs = strings.Repeat("cd", 20)
	if err := installDaemonOn(h, "person"); err != nil {
		t.Fatalf("the second run: %v", err)
	}
	if slices.Contains(f.calls, "commit-refused") || f.record.Program != f.file || f.record.UpdatingProgram != "" {
		t.Fatalf("calls %v, record %+v", f.calls, f.record)
	}
}

func TestAnUpdateThatFailedAfterThePublishRunsAgainWithAnotherProgram(t *testing.T) {
	f, h := installedFake(t)
	f.stale["gui/501/ai.taskto.node.session"] = true
	if err := updateDaemonOn(h); err == nil {
		t.Fatal("the stale node was accepted")
	}
	delete(f.stale, "gui/501/ai.taskto.node.session")
	f.stageAs = strings.Repeat("ef", 20)
	if err := updateDaemonOn(h); err != nil {
		t.Fatalf("the update run again: %v", err)
	}
	if slices.Contains(f.calls, "commit-refused") || f.record.Program != f.file {
		t.Fatalf("calls %v, record %+v", f.calls, f.record)
	}
}

func TestUninstallHandsTheRecordToTheRemovalOfTheProgram(t *testing.T) {
	f, h := installedFake(t)
	want := f.record.Program
	if want == "" {
		t.Fatal("the install recorded no hash of the program")
	}
	if err := uninstallDaemonOn(h); err != nil {
		t.Fatal(err)
	}
	if f.removedProgram.Program != want {
		t.Fatalf("the removal was given %+v", f.removedProgram)
	}
}

func TestUninstallClearsTheStagingFilesBeforeItLoadsTheRecordsThatCouldRefuse(t *testing.T) {
	f, h := installedFake(t)
	if err := uninstallDaemonOn(h); err != nil {
		t.Fatal(err)
	}
	lock, staging, load := slices.Index(f.calls, "lock"), slices.Index(f.calls, "staging"), slices.Index(f.calls, "load")
	if lock < 0 || staging < lock || load < staging {
		t.Fatalf("order %v", f.calls)
	}
}

func TestStoppingTheStackBootsTheDaemonOutAndWaitsForItsProcessBeforeTheNodesJob(t *testing.T) {
	f, h := installedFake(t)
	rec := f.record
	if err := h.stopStack(rec); err != nil {
		t.Fatal(err)
	}
	daemon, session := slices.Index(f.calls, "bootout system/ai.taskto.node"), slices.Index(f.calls, "bootout gui/501/ai.taskto.node.session")
	if daemon < 0 || session < daemon {
		t.Fatalf("the node's job was booted out while the daemon that restarts it could still run: %v", f.calls)
	}
	f, h = installedFake(t)
	f.lingering["system/ai.taskto.node"] = true
	err := h.stopStack(f.record)
	if !errors.Is(err, errDaemonStillRunning) {
		t.Fatalf("a daemon process that outlived its job: %v", err)
	}
	if daemon, session = slices.Index(f.calls, "bootout system/ai.taskto.node"), slices.Index(f.calls, "bootout gui/501/ai.taskto.node.session"); daemon < 0 || session < daemon {
		t.Fatalf("%v", f.calls)
	}
}

func TestAnUpdateRefusesANodeJobWithTheRightProgramFromAnotherPlistOrWithOtherArguments(t *testing.T) {
	session := "gui/501/ai.taskto.node.session"
	for name, damage := range map[string]func(f *fakeDaemon){
		"another plist":   func(f *fakeDaemon) { f.jobPlist[session] = "/Users/person/Library/LaunchAgents/evil.plist" },
		"other arguments": func(f *fakeDaemon) { f.jobVerb[session] = "supervise" },
	} {
		t.Run(name, func(t *testing.T) {
			f, h := installedFake(t)
			damage(f)
			if err := updateDaemonOn(h); !errors.Is(err, errDaemonNotRunning) {
				t.Fatalf("got %v", err)
			}
			if len(f.jobs) != 0 {
				t.Fatalf("the stack was not stopped: %v", f.jobs)
			}
			if f.record.Updating == "" {
				t.Fatalf("the refused update is recorded as done: %+v", f.record)
			}
		})
	}
}

func TestTheSameProgramIsNotAlreadyInstalledWhenTheNodeJobIsFromAnotherPlist(t *testing.T) {
	session := "gui/501/ai.taskto.node.session"
	f, h := installedFake(t)
	f.stale["same"] = true
	f.jobPlist[session] = "/Users/person/Library/LaunchAgents/evil.plist"
	if _, err := h.verifyStack(h.launchctl, f.record, f.record.CDHash); !errors.Is(err, errDaemonNotRunning) {
		t.Fatalf("got %v", err)
	}
}

func TestAnUpdateSucceedsOnlyOnceTheBoundNodeIsRunningAndWaitsForItWithinTheBound(t *testing.T) {
	f, h := installedFake(t)
	f.nodeAfter = 1
	h.pairWait = daemonWait{attempts: 6, sleep: func(time.Duration) {}}
	if err := updateDaemonOn(h); err != nil {
		t.Fatal(err)
	}
	if pid := f.jobs["gui/501/ai.taskto.node.session"]; pid == 0 || f.jobHash[pid] != f.program {
		t.Fatalf("the update returned before the node ran the new program: %v %v", f.jobs, f.jobHash)
	}
	if f.record.Updating != "" || f.record.CDHash != f.program {
		t.Fatalf("%+v", f.record)
	}
	f, h = installedFake(t)
	f.nodeAfter = 10
	h.pairWait = daemonWait{attempts: 4, sleep: func(time.Duration) {}}
	if err := updateDaemonOn(h); !errors.Is(err, errDaemonNotRunning) {
		t.Fatalf("a node that came after the bound: %v", err)
	}
	if len(f.jobs) != 0 {
		t.Fatalf("the stack was not stopped: %v", f.jobs)
	}
}

func olderServices(f *fakeDaemon, daemon bool) daemonRecord {
	before := f.record
	f.record.SessionPlist = sha256Hex([]byte("an older session plist"))
	if daemon {
		f.record.DaemonPlist = sha256Hex([]byte("an older daemon plist"))
	}
	return before
}

func TestAnUpdateRewritesServiceFilesWhoseTemplateChangedAndRecordsTheirNewHashes(t *testing.T) {
	f, h := installedFake(t)
	current := olderServices(f, false)
	older := f.record
	if err := updateDaemonOn(h); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(f.calls, "services") {
		t.Fatalf("the service files were not written again: %v", f.calls)
	}
	if !f.record.servicesAs(current) || f.record.PriorServices != "" {
		t.Fatalf("record %+v", f.record)
	}
	if !slices.Contains(f.calls, "kickstart -k system/ai.taskto.node") || slices.Contains(f.calls, "bootout system/ai.taskto.node") {
		t.Fatalf("an unchanged daemon plist needs only a restart: %v", f.calls)
	}
	if older.SessionPlist == f.record.SessionPlist {
		t.Fatal("the older hash was kept")
	}
}

func TestAnUpdateWhoseDaemonPlistChangedLoadsItAgainInsteadOfRestartingTheOldOne(t *testing.T) {
	f, h := installedFake(t)
	olderServices(f, true)
	if err := updateDaemonOn(h); err != nil {
		t.Fatal(err)
	}
	out := slices.Index(f.calls, "bootout system/ai.taskto.node")
	in := slices.Index(f.calls, "bootstrap system /unit/d.plist")
	if out < 0 || in < out || slices.Contains(f.calls, "kickstart -k system/ai.taskto.node") {
		t.Fatalf("calls %v", f.calls)
	}
}

func TestAnUpdateOfTheSameProgramStillRewritesChangedServiceFiles(t *testing.T) {
	f, h := installedFake(t)
	f.stale["same"] = true
	olderServices(f, false)
	if err := updateDaemonOn(h); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(f.calls, "services") {
		t.Fatalf("the same program skipped changed service files: %v", f.calls)
	}
}

func TestAnUpdateInterruptedAfterRecordingTheNewServiceHashesWritesTheFilesOnTheRetry(t *testing.T) {
	f, h := installedFake(t)
	olderServices(f, true)
	f.failAt = "services"
	if err := updateDaemonOn(h); err == nil {
		t.Fatal("the interrupted update succeeded")
	}
	if f.record.PriorServices == "" {
		t.Fatalf("the prior hashes were not kept for the retry: %+v", f.record)
	}
	f.calls = nil
	if err := updateDaemonOn(h); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(f.calls, "services") || !slices.Contains(f.calls, "bootstrap system /unit/d.plist") || slices.Contains(f.calls, "kickstart -k system/ai.taskto.node") || f.record.PriorServices != "" {
		t.Fatalf("calls %v record %+v", f.calls, f.record)
	}
}
