package nodes

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

const (
	fxGateID     = 399
	fxPersonID   = 501
	fxLogin      = "alice"
	fxHome       = "/Users/alice"
	fxUserUUID   = "11111111-1111-1111-1111-111111111111"
	fxGroupUUID  = "22222222-2222-2222-2222-222222222222"
	fxPersonUUID = "33333333-3333-3333-3333-333333333333"
	fxCDHash     = "0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f"
	fxOtherHash  = "abababababababababababababababababababab"
	fxDaemonPID  = 4242
	fxSessionPID = 4343
)

type doctorFixture struct {
	t         *testing.T
	paths     daemonPaths
	agents    string
	rec       daemonRecord
	meta      supervisorMetadata
	intent    installIntent
	witness   accountWitness
	directory *fakeDirectory
	signer    *fakeSigner
	jobs      map[string]string
	disabled  string
	running   map[int]string
	procs     []doctorProcess
	groups    string
	sudo      string
	sudoErr   error
	self      string
	selfSame  bool
	noRecord  bool
	noIntent  bool
	jobDir    string
	acls      map[string]bool
	host      macDoctorHost
}

func jobText(program string, pid int) string {
	return "job = {\n\tstate = running\n\n\tprogram = " + program + "\n\tpid = " + strconv.Itoa(pid) + "\n}\n"
}

func newDoctorFixture(t *testing.T) *doctorFixture {
	t.Helper()
	paths := fixturePaths(t)
	f := &doctorFixture{t: t, paths: paths, agents: t.TempDir(), directory: newFakeDirectory(), signer: &fakeSigner{valid: true, runtime: true, cdhash: fxCDHash},
		running: map[int]string{fxDaemonPID: fxCDHash, fxSessionPID: fxCDHash}, disabled: "disabled services = {\n}\n",
		groups: "_taskto-ci-unit everyone localaccounts _lpoperator com.apple.sharepoint.group.1\n",
		sudo:   "User _taskto-ci-unit is not allowed to run sudo on a-host.\n"}
	f.intent = installIntent{InstallID: strings.Repeat("ab", 16), Account: paths.account, UID: fxGateID, GID: fxGateID, Phase: phaseRecorded,
		UserGeneratedUID: fxUserUUID, GroupGeneratedUID: fxGroupUUID, UserState: createCreated, GroupState: createCreated}
	f.rec = daemonRecord{InstallID: strings.Repeat("cd", 16), Phase: phaseLoaded, Label: paths.label, Person: fxLogin, PersonUID: fxPersonID, Version: "v1.0.0", CDHash: fxCDHash,
		Program: strings.Repeat("e", 64), DaemonPlist: strings.Repeat("a", 64), SessionPlist: strings.Repeat("b", 64), NewsyslogFile: strings.Repeat("c", 64),
		Log: madeMade, StateDir: madeMade, Metadata: madeMade}
	f.meta = supervisorMetadata{GateUID: fxGateID, GateGID: fxGateID, NodeUID: fxPersonID, NodeGID: 20, NodeHome: fxHome}
	f.witness = accountWitness{NodeLogin: fxLogin, HomeIno: 7, BirthSec: 1, NodeGeneratedUID: fxPersonUUID, GateGeneratedUID: fxUserUUID, NodeUID: fxPersonID, NodeHome: fxHome}
	f.directory.add(f.intent.groupPath(), nil)
	f.directory.add(f.intent.userPath(), nil)
	f.directory.add("/Users/"+fxLogin, map[string]string{"UniqueID": "501", "PrimaryGroupID": "20", "NFSHomeDirectory": fxHome})
	f.jobs = map[string]string{
		"system/" + paths.label:                                jobText(paths.program, fxDaemonPID),
		sessionDomain(fxPersonID):                              "domain = {\n}\n",
		sessionDomain(fxPersonID) + "/" + paths.sessionLabel(): jobText(paths.program, fxSessionPID),
	}
	f.self = filepath.Join(filepath.Dir(paths.nodeDir), "self")
	f.host = macDoctorHost{
		paths: paths, root: func() bool { return true }, platform: func() error { return nil }, sip: func() error { return nil },
		launchctl: f.launchctl, codesign: f.codesign, idTool: func(...string) (string, error) { return f.groups, nil },
		sudoTool: func(...string) (string, error) { return f.sudo, f.sudoErr }, dscl: f.directory.run,
		running: func(pid int) (string, error) {
			if pid == 0 {
				return fxCDHash, nil
			}
			if hash, ok := f.running[pid]; ok {
				return hash, nil
			}
			return "", errors.New("no such process")
		},
		processes: func() ([]doctorProcess, error) { return f.procs, nil }, self: func() (string, error) { return f.self, nil },
		own: func() int { return 1000 }, reach: func(string) error { return nil }, sandbox: func() (bool, bool) { return true, true },
		load:     func() (daemonRecord, bool, error) { return f.rec, !f.noRecord, nil },
		intent:   func() (installIntent, bool, error) { return f.intent, !f.noIntent, nil },
		metadata: func() (supervisorMetadata, error) { return f.meta, nil },
		witness:  func() ([]byte, error) { return json.Marshal(f.witness) },
		agents:   f.agents,
		jobDirs:  func(string) []string { return []string{f.jobDir} },
		acl:      func(path string) (bool, error) { return f.acls[path], nil },
		protect:  sourceProtection{owner: func(uid uint32) bool { return uid == installOwnerUID }, pathACL: func(string) (bool, error) { return false, nil }, top: filepath.Dir(paths.nodeDir)},
	}
	f.selfSame = true
	f.jobDir, f.acls = t.TempDir(), map[string]bool{}
	program := canonicalInstallPath(paths.program)
	f.procs = []doctorProcess{{fxDaemonPID, 1, program}, {5000, fxDaemonPID, program}, {fxSessionPID, 1, program}, {1000, 1, program}, {7000, 1, "/bin/sleep"}}
	f.writeAll()
	return f
}

func (f *doctorFixture) launchctl(args ...string) (string, error) {
	switch args[0] {
	case "print":
		text, ok := f.jobs[args[1]]
		if !ok {
			return "", &toolExit{code: launchctlNoService}
		}
		return text, nil
	case "print-disabled":
		return f.disabled, nil
	}
	return "", errToolRefused
}

func (f *doctorFixture) codesign(args ...string) (string, error) {
	if args[len(args)-1] == f.self {
		other := *f.signer
		other.cdhash = fxOtherHash
		if f.selfSame {
			other.cdhash = f.signer.cdhash
		}
		return other.codesign(args...)
	}
	return f.signer.codesign(args...)
}

func (f *doctorFixture) write(path string, mode os.FileMode, data []byte) {
	f.t.Helper()
	if err := os.WriteFile(path, data, mode); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		f.t.Fatal(err)
	}
}

func (f *doctorFixture) writeAll() {
	f.t.Helper()
	p := f.paths
	f.write(p.daemonPlist, 0644, p.daemonPlistBytes())
	f.write(p.sessionPlist, 0644, p.sessionPlistBytes())
	f.write(p.newsyslog, 0644, p.newsyslogBytes())
	f.write(p.log, 0600, nil)
	f.write(p.program, 0755, []byte("program"))
	f.write(f.self, 0755, []byte("program"))
	if err := os.Mkdir(p.state, 0700); err != nil {
		f.t.Fatal(err)
	}
	f.excludeState()
	f.saveRecords()
}

func (f *doctorFixture) excludeState() {
	f.t.Helper()
	fd, err := unix.Open(f.paths.state, unix.O_RDONLY|unix.O_DIRECTORY, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = unix.Close(fd) }()
	if err = excludeFromBackup(fd); err != nil {
		f.t.Fatal(err)
	}
}

func (f *doctorFixture) saveRecords() {
	f.t.Helper()
	f.directory.records[f.intent.groupPath()]["GeneratedUID"] = f.intent.GroupGeneratedUID
	f.directory.records[f.intent.userPath()]["GeneratedUID"] = f.intent.UserGeneratedUID
	f.directory.records["/Users/"+fxLogin]["GeneratedUID"] = fxPersonUUID
	for _, attr := range f.intent.groupAttrs() {
		f.directory.records[f.intent.groupPath()][attr.key] = attr.value
	}
	for _, attr := range f.intent.userAttrs() {
		f.directory.records[f.intent.userPath()][attr.key] = attr.value
	}
}

func (f *doctorFixture) state() *macDoctorState {
	f.t.Helper()
	var s macDoctorState
	if err := f.host.records(&s); err != nil || !s.usable {
		f.t.Fatalf("the records of the baseline: %v", err)
	}
	return &s
}

func (f *doctorFixture) outcomes(root bool) map[string]string {
	f.t.Helper()
	f.host.root = func() bool { return root }
	results, _ := f.host.results("https://example.invalid")
	got := map[string]string{}
	for _, r := range results {
		got[r.check.id] = r.result
	}
	return got
}

func TestTheRecordsOfAGoodInstallAgreeWithEachOther(t *testing.T) {
	f := newDoctorFixture(t)
	s := f.state()
	if s.rec.CDHash != fxCDHash || s.meta.GateUID != fxGateID || s.intent.UserGeneratedUID != fxUserUUID || s.witness.NodeLogin != fxLogin {
		t.Fatalf("%+v", s)
	}
}

func TestTheRecordsCheckFailsForEachWayTheRecordsCanDisagree(t *testing.T) {
	for name, change := range map[string]func(f *doctorFixture){
		"no daemon record":               func(f *doctorFixture) { f.noRecord = true },
		"the daemon record not loaded":   func(f *doctorFixture) { f.rec.Phase = phaseFiles; f.saveRecords() },
		"the account record in progress": func(f *doctorFixture) { f.intent.Phase = phaseAccount; f.saveRecords() },
		"no account record":              func(f *doctorFixture) { f.noIntent = true },
		"gate uid":                       func(f *doctorFixture) { f.meta.GateUID++ },
		"gate gid":                       func(f *doctorFixture) { f.meta.GateGID++ },
		"person uid":                     func(f *doctorFixture) { f.meta.NodeUID++ },
		"person is root":                 func(f *doctorFixture) { f.meta.NodeUID, f.rec.PersonUID, f.witness.NodeUID = 0, 0, 0 },
		"person is the gate": func(f *doctorFixture) {
			f.meta.NodeUID, f.rec.PersonUID, f.witness.NodeUID = fxGateID, fxGateID, fxGateID
			f.saveRecords()
		},
		"witness person uid":       func(f *doctorFixture) { f.witness.NodeUID++ },
		"witness login":            func(f *doctorFixture) { f.witness.NodeLogin = "bob" },
		"witness home":             func(f *doctorFixture) { f.witness.NodeHome = "/Users/bob" },
		"witness has no person id": func(f *doctorFixture) { f.witness.NodeGeneratedUID = "" },
		"witness gate id":          func(f *doctorFixture) { f.witness.GateGeneratedUID = fxGroupUUID },
		"witness unreadable":       func(f *doctorFixture) { f.host.witness = func() ([]byte, error) { return nil, unix.EIO } },
		"witness not a witness":    func(f *doctorFixture) { f.host.witness = func() ([]byte, error) { return []byte("{}"), nil } },
		"metadata unreadable": func(f *doctorFixture) {
			f.host.metadata = func() (supervisorMetadata, error) { return supervisorMetadata{}, unix.EIO }
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDoctorFixture(t)
			change(f)
			var s macDoctorState
			if err := f.host.records(&s); err == nil || s.usable {
				t.Fatalf("the records were accepted: %+v", s)
			}
		})
	}
}

func TestTheServiceCheckNeedsTheDaemonRunningTheInstalledProgramWithTheRecordedHash(t *testing.T) {
	for name, change := range map[string]func(f *doctorFixture){
		"not loaded": func(f *doctorFixture) { delete(f.jobs, "system/"+f.paths.label) },
		"waiting": func(f *doctorFixture) {
			f.jobs["system/"+f.paths.label] = "job = {\n\tstate = waiting\n\tprogram = " + f.paths.program + "\n}\n"
		},
		"another program": func(f *doctorFixture) { f.jobs["system/"+f.paths.label] = jobText("/tmp/other", fxDaemonPID) },
		"no program line": func(f *doctorFixture) {
			f.jobs["system/"+f.paths.label] = "job = {\n\tstate = running\n\tpid = 4242\n}\n"
		},
		"another hash": func(f *doctorFixture) { f.running[fxDaemonPID] = fxOtherHash },
		"the installed program is not the recorded one": func(f *doctorFixture) { f.signer.cdhash = fxOtherHash },
		"process unreadable":                            func(f *doctorFixture) { delete(f.running, fxDaemonPID) },
		"launchctl fails": func(f *doctorFixture) {
			f.host.launchctl = func(...string) (string, error) { return "", errors.New("x") }
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDoctorFixture(t)
			s := f.state()
			if err := f.host.serviceRuns(s); err != nil {
				t.Fatalf("the baseline: %v", err)
			}
			change(f)
			if err := f.host.serviceRuns(s); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

func TestTheUnitCheckIsTheTemplateByteForByteWithTheRightModeAndNoStrayJob(t *testing.T) {
	for name, change := range map[string]func(f *doctorFixture){
		"daemon plist changed": func(f *doctorFixture) { f.write(f.paths.daemonPlist, 0644, append(f.paths.daemonPlistBytes(), ' ')) },
		"session plist changed": func(f *doctorFixture) {
			f.write(f.paths.sessionPlist, 0644, bytes.ReplaceAll(f.paths.sessionPlistBytes(), []byte("Aqua"), []byte("Background")))
		},
		"daemon plist missing": func(f *doctorFixture) { _ = os.Remove(f.paths.daemonPlist) },
		"plist mode":           func(f *doctorFixture) { f.write(f.paths.daemonPlist, 0664, f.paths.daemonPlistBytes()) },
		"plist group":          func(f *doctorFixture) { installOwnerGID++ },
		"plist is a link": func(f *doctorFixture) {
			_ = os.Remove(f.paths.daemonPlist)
			f.write(f.paths.daemonPlist+".real", 0644, f.paths.daemonPlistBytes())
			_ = os.Symlink(f.paths.daemonPlist+".real", f.paths.daemonPlist)
		},
		"session plist in the agents directory": func(f *doctorFixture) {
			f.write(filepath.Join(f.agents, f.paths.sessionLabel()+".plist"), 0644, f.paths.sessionPlistBytes())
		},
		"a job that is only loaded and runs the program": func(f *doctorFixture) {
			f.write(filepath.Join(f.jobDir, "other.plist"), 0644, []byte("<string>"+f.paths.program+"</string>"))
		},
		"a signed-out person leaves no way to hide a stray": func(f *doctorFixture) {
			delete(f.jobs, f.host.sessionTargetOf(fxPersonID))
			f.procs = append(f.procs, doctorProcess{pid: 9000, ppid: 0, path: canonicalInstallPath(f.paths.program)})
		},
		"another job runs the program": func(f *doctorFixture) {
			f.procs = []doctorProcess{{pid: 9000, ppid: 1, path: canonicalInstallPath(f.paths.program)}}
		},
		"the process list is unreadable": func(f *doctorFixture) {
			f.host.processes = func() ([]doctorProcess, error) { return nil, errors.New("x") }
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDoctorFixture(t)
			s := f.state()
			if err := f.host.unit(s); err != nil {
				t.Fatalf("the baseline: %v", err)
			}
			change(f)
			if err := f.host.unit(s); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

func TestAJobFileThatDoesNotNameTheProgramOrIsNotAPlistIsLeftAlone(t *testing.T) {
	f := newDoctorFixture(t)
	s := f.state()
	f.write(filepath.Join(f.jobDir, "other.plist"), 0644, []byte("<string>/usr/bin/true</string>"))
	f.write(filepath.Join(f.jobDir, "huge.plist"), 0644, append([]byte(f.paths.program), make([]byte, doctorPlistLimit)...))
	f.write(filepath.Join(f.jobDir, "notes.txt"), 0644, []byte(f.paths.program))
	_ = os.Symlink(f.paths.program, filepath.Join(f.jobDir, "link.plist"))
	f.write(filepath.Join(f.jobDir, filepath.Base(f.paths.daemonPlist)), 0644, []byte(f.paths.program))
	f.host.jobDirs = func(string) []string { return []string{f.jobDir, filepath.Join(f.jobDir, "missing")} }
	f.host.paths.daemonPlist = filepath.Join(f.jobDir, filepath.Base(f.paths.daemonPlist))
	if err := f.host.noStrayJobFile(s.meta.NodeHome); err != nil {
		t.Fatal(err)
	}
	f.host.jobDirs = func(string) []string { return []string{f.paths.program} }
	if err := f.host.noStrayJobFile(s.meta.NodeHome); err == nil {
		t.Fatal("a directory that cannot be listed was accepted")
	}
}

func TestOnlyTheStackAndTheDoctorItselfMayRunTheInstalledProgram(t *testing.T) {
	program := "/p/taskto"
	all := []doctorProcess{
		{pid: 100, ppid: 1, path: program}, {pid: 101, ppid: 100, path: program}, {pid: 102, ppid: 101, path: program},
		{pid: 200, ppid: 1, path: program}, {pid: 201, ppid: 200, path: "/bin/sh"}, {pid: 300, ppid: 1, path: "/bin/sleep"},
		{pid: 400, ppid: 1, path: ""},
	}
	if otherProgramRuns(all[:3], program, map[int]bool{100: true}) {
		t.Fatal("the daemon's own children were counted as strangers")
	}
	if !otherProgramRuns(all[:4], program, map[int]bool{100: true}) {
		t.Fatal("a separate job running the program was missed")
	}
	if otherProgramRuns(all, program, map[int]bool{100: true, 200: true}) {
		t.Fatal("the session node was counted as a stranger")
	}
	if otherProgramRuns(all[4:], program, map[int]bool{}) {
		t.Fatal("a program that is not ours was counted")
	}
	if !otherProgramRuns([]doctorProcess{{pid: 500, ppid: 0, path: program}}, program, map[int]bool{0: true}) {
		t.Fatal("the end of an ancestry was trusted")
	}
	loop := []doctorProcess{{pid: 10, ppid: 11, path: program}, {pid: 11, ppid: 10, path: "/bin/sh"}}
	if !otherProgramRuns(loop, program, map[int]bool{}) {
		t.Fatal("a loop of parents hid a stranger")
	}
}

func TestAListOfBackgroundItemsThatIsNotOneIsAFailureNotAnEnabledDaemon(t *testing.T) {
	f := newDoctorFixture(t)
	for _, text := range []string{"", "something else entirely\n", "services = {\n}\n"} {
		f.disabled = text
		if err := f.host.backgroundItems(); err == nil || errors.Is(err, errDoctorDisabled) {
			t.Errorf("%q: %v", text, err)
		}
	}
	f.disabled = "disabled services = {\n}\n"
	if err := f.host.backgroundItems(); err != nil {
		t.Fatal(err)
	}
}

func TestADaemonTheyBootedOutOfTheSwitchedOffItemIsDisabledAndNotAFailureOfTheService(t *testing.T) {
	f := newDoctorFixture(t)
	f.state()
	delete(f.jobs, "system/"+f.paths.label)
	delete(f.jobs, f.host.sessionTargetOf(fxPersonID))
	f.host.root = func() bool { return true }
	if got := f.outcomes(true); got["service"] != doctorFailedResult || got["session"] != doctorFailedResult {
		t.Fatalf("the baseline: %v", got)
	}
	f.disabled = "disabled services = {\n\t\"" + f.paths.label + "\" => disabled\n}\n"
	if got := f.outcomes(true); got["service"] != doctorDisabledResult || got["session"] != doctorDisabledResult || got["background-items"] != doctorDisabledResult {
		t.Fatalf("%v", got)
	}
}

func TestAnUpdateThatIsNotFinishedOrAnInstallThatIsNotCompleteFailsTheRecords(t *testing.T) {
	for name, change := range map[string]func(r *daemonRecord){
		"an update under way":          func(r *daemonRecord) { r.Updating = fxOtherHash },
		"a program being replaced":     func(r *daemonRecord) { r.UpdatingProgram = strings.Repeat("d", 64) },
		"no hash of the program":       func(r *daemonRecord) { r.CDHash = "" },
		"no digest of the program":     func(r *daemonRecord) { r.Program = "" },
		"no hash of the daemon plist":  func(r *daemonRecord) { r.DaemonPlist = "" },
		"no hash of the session plist": func(r *daemonRecord) { r.SessionPlist = "" },
		"no hash of the rotation":      func(r *daemonRecord) { r.NewsyslogFile = "" },
		"a log not made":               func(r *daemonRecord) { r.Log = madeCreating },
		"a state not made":             func(r *daemonRecord) { r.StateDir = madeCreating },
		"a record not made":            func(r *daemonRecord) { r.Metadata = madeCreating },
	} {
		t.Run(name, func(t *testing.T) {
			f := newDoctorFixture(t)
			change(&f.rec)
			var s macDoctorState
			if err := f.host.records(&s); err == nil || s.usable {
				t.Fatal("accepted")
			}
		})
	}
}

func TestADisabledDaemonIsSaidAsTheirChoiceAndAnUnreadableListIsAFailure(t *testing.T) {
	f := newDoctorFixture(t)
	if err := f.host.backgroundItems(); err != nil {
		t.Fatal(err)
	}
	f.disabled = "disabled services = {\n\t\"" + f.paths.label + "\" => disabled\n}\n"
	if err := f.host.backgroundItems(); !errors.Is(err, errDoctorDisabled) {
		t.Fatalf("%v", err)
	}
	f.host.launchctl = func(...string) (string, error) { return "", errors.New("x") }
	if err := f.host.backgroundItems(); err == nil || errors.Is(err, errDoctorDisabled) {
		t.Fatalf("%v", err)
	}
}

func TestThePlatformIsMacOS14OrLaterOnAppleSiliconUnderLaunchd(t *testing.T) {
	for name, c := range map[string]struct {
		version string
		arm64   uint32
		init    string
		ok      bool
	}{
		"good": {"14.0", 1, "launchd", true}, "newer": {"26.1", 1, "launchd", true},
		"too old": {"13.6", 1, "launchd", false}, "not apple silicon": {"15.0", 0, "launchd", false},
		"not launchd": {"15.0", 1, "init", false}, "not a version": {"x", 1, "launchd", false},
	} {
		if err := checkDoctorPlatform("arm64", c.version, c.arm64, c.init); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
