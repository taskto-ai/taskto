package nodes

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestTheProgramCheckNeedsTheInstalledCopyToBeTheRecordedOneHardenedRootsAndNotQuarantined(t *testing.T) {
	for name, change := range map[string]func(f *doctorFixture){
		"unsigned":              func(f *doctorFixture) { f.signer.valid = false },
		"no runtime":            func(f *doctorFixture) { f.signer.runtime = false },
		"get-task-allow":        func(f *doctorFixture) { f.signer.taskAllow = true },
		"mode":                  func(f *doctorFixture) { _ = os.Chmod(f.paths.program, 0775) },
		"setuid":                func(f *doctorFixture) { _ = os.Chmod(f.paths.program, os.ModeSetuid|0755) },
		"setgid":                func(f *doctorFixture) { _ = os.Chmod(f.paths.program, os.ModeSetgid|0755) },
		"sticky":                func(f *doctorFixture) { _ = os.Chmod(f.paths.program, os.ModeSticky|0755) },
		"not the recorded hash": func(f *doctorFixture) { f.rec.CDHash = fxOtherHash },
		"not the recorded digest": func(f *doctorFixture) {
			f.rec.Program = strings.Repeat("0", 64)
		},
		"a changed copy with the recorded hash": func(f *doctorFixture) { f.write(f.paths.program, 0755, []byte("another program")) },
		"another owner":                         func(f *doctorFixture) { installOwnerUID++ },
		"missing":                               func(f *doctorFixture) { _ = os.Remove(f.paths.program) },
		"quarantined": func(f *doctorFixture) {
			if err := unix.Setxattr(f.paths.program, doctorQuarantine, []byte("0083;00000000;x;"), 0); err != nil {
				t.Fatal(err)
			}
		},
		"an ancestor others can change": func(f *doctorFixture) { f.host.protect.owner = func(uint32) bool { return false } },
		"an ancestor with a write entry": func(f *doctorFixture) {
			f.host.protect.pathACL = func(string) (bool, error) { return true, nil }
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDoctorFixture(t)
			s := f.state()
			if err := f.host.program(s); err != nil {
				t.Fatalf("the baseline: %v", err)
			}
			change(f)
			s.rec = f.rec
			if err := f.host.program(s); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

func TestAnInstalledProgramWithAnySpecialModeBitIsNotTheOneInstallWrites(t *testing.T) {
	f := newDoctorFixture(t)
	if err := checkProgramFile(f.paths.program); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []os.FileMode{os.ModeSetuid | 0755, os.ModeSetgid | 0755, os.ModeSticky | 0755} {
		if err := os.Chmod(f.paths.program, mode); err != nil {
			t.Fatal(err)
		}
		if err := checkProgramFile(f.paths.program); !errors.Is(err, errProgramFile) {
			t.Errorf("%v: %v", mode, err)
		}
	}
}

func TestAPlistWithTheSameBytesAndModeButAWriteEntryFailsTheUnitCheckOnARealFile(t *testing.T) {
	f := newDoctorFixture(t)
	s := f.state()
	f.host.writable = pathWritableByACL
	if err := f.host.unit(s); err != nil {
		t.Fatalf("the baseline: %v", err)
	}
	if out, err := exec.Command("/bin/chmod", "+a", "everyone allow write", f.paths.sessionPlist).CombinedOutput(); err != nil {
		t.Skipf("no access list on this file system: %v: %s", err, out)
	}
	if got := f.digestOf(f.paths.sessionPlist); got != f.rec.SessionPlist {
		t.Fatalf("the bytes changed: %s", got)
	}
	if err := f.host.unit(s); err == nil {
		t.Fatal("a plist others can write through an access list was accepted")
	}
}

func TestTheJobPlistsExecutableIsItsProgramElseTheFirstArgumentAndNothingElse(t *testing.T) {
	for name, c := range map[string]struct {
		keys  string
		want  string
		found bool
	}{
		"a program":                    {programKey("/a/b"), "/a/b", true},
		"an argument":                  {argumentsKey("/a/b", "node", "run"), "/a/b", true},
		"the program wins":             {argumentsKey("/c/d") + programKey("/a/b"), "/a/b", true},
		"a data argument":              {argumentsKey("/usr/bin/true", "/a/b"), "/usr/bin/true", true},
		"a character reference":        {programKey("/a/&#98;"), "/a/b", true},
		"a hex character reference":    {programKey("/a/&#x62;"), "/a/b", true},
		"an entity":                    {programKey("/a&amp;b"), "/a&b", true},
		"a nested dictionary":          {"<key>Other</key><dict><key>Program</key><string>/a/b</string></dict>", "", false},
		"a value that is not a string": {"<key>Program</key><true/>", "", false},
		"no program":                   {"<key>Label</key><string>x</string>", "", false},
		"an empty list":                {"<key>ProgramArguments</key><array/>", "", false},
	} {
		got, found, err := plistExecutable(jobPlist(c.keys))
		if err != nil || found != c.found || got != c.want {
			t.Errorf("%s: %q %v %v", name, got, found, err)
		}
	}
	for name, text := range map[string]string{
		"not xml":                 "Program",
		"not a plist":             "<dict/>",
		"a plist with no value":   "<plist/>",
		"a key with no value":     string(jobPlist("<key>Program</key>")),
		"a value with no key":     string(jobPlist("<string>/a/b</string>")),
		"the same key twice":      string(jobPlist(programKey("/a") + programKey("/b"))),
		"a cut file":              string(jobPlist(programKey("/a")))[:60],
		"an unknown entity":       string(jobPlist(programKey("/a&unknown;"))),
		"a character set to read": "<?xml version=\"1.0\" encoding=\"UTF-16\"?><plist><dict/></plist>",
	} {
		if _, _, err := plistExecutable([]byte(text)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestThePlistToolReadsRealXMLAndBinaryFilesAndRefusesAnythingButItsOneForm(t *testing.T) {
	dir := t.TempDir()
	xmlFile := filepath.Join(dir, "x.plist")
	if err := os.WriteFile(xmlFile, jobPlist(programKey("/a/ta&#115;k")), 0644); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(dir, "b.plist")
	if err := os.WriteFile(binary, jobPlist(argumentsKey("/a/task", "node")), 0644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(plutilProgram, "-convert", "binary1", binary).CombinedOutput(); err != nil {
		t.Skipf("plutil: %v: %s", err, out)
	}
	for file, want := range map[string]string{xmlFile: "/a/task", binary: "/a/task"} {
		converted, err := runPlutil("-convert", "xml1", "-o", "-", "--", file)
		if err != nil {
			t.Fatal(err)
		}
		if got, found, err := plistExecutable([]byte(converted)); err != nil || !found || got != want {
			t.Errorf("%s: %q %v %v", file, got, found, err)
		}
	}
	for _, args := range [][]string{{}, {"-p", xmlFile}, {"-convert", "xml1", "-o", "-", "--", "relative"}, {"-convert", "json", "-o", "-", "--", xmlFile}, {"-convert", "xml1", "-o", xmlFile, "--", xmlFile}, {"-convert", "xml1", "-o", "-", "--", xmlFile, xmlFile}} {
		if _, err := runPlutil(args...); !errors.Is(err, errToolRefused) {
			t.Errorf("%q: %v", args, err)
		}
	}
}

func TestTheAccountsCheckComparesBothDirectoryRecordsTheGroupsTheSudoRulesAndThePerson(t *testing.T) {
	for name, change := range map[string]func(f *doctorFixture, s *macDoctorState){
		"the gate's user changed": func(f *doctorFixture, _ *macDoctorState) {
			f.directory.records[f.intent.userPath()]["UserShell"] = "/bin/zsh"
		},
		"the gate is visible": func(f *doctorFixture, _ *macDoctorState) { f.directory.records[f.intent.userPath()]["IsHidden"] = "0" },
		"the gate's id": func(f *doctorFixture, _ *macDoctorState) {
			f.directory.records[f.intent.userPath()]["UniqueID"] = "398"
		},
		"the gate's user replaced": func(f *doctorFixture, _ *macDoctorState) {
			f.directory.records[f.intent.userPath()]["GeneratedUID"] = "99999999-9999-9999-9999-999999999999"
		},
		"the gate's group replaced": func(f *doctorFixture, _ *macDoctorState) {
			f.directory.records[f.intent.groupPath()]["GeneratedUID"] = "99999999-9999-9999-9999-999999999999"
		},
		"the gate's group gone": func(f *doctorFixture, _ *macDoctorState) { delete(f.directory.records, f.intent.groupPath()) },
		"the gate's user gone":  func(f *doctorFixture, _ *macDoctorState) { delete(f.directory.records, f.intent.userPath()) },
		"an attribute missing": func(f *doctorFixture, _ *macDoctorState) {
			delete(f.directory.records[f.intent.userPath()], "UserShell")
		},
		"in the admin group": func(f *doctorFixture, _ *macDoctorState) { f.groups += "admin\n" },
		"in the staff group": func(f *doctorFixture, _ *macDoctorState) { f.groups += "staff\n" },
		"the groups are unknown": func(f *doctorFixture, _ *macDoctorState) {
			f.host.idTool = func(...string) (string, error) { return "", errors.New("x") }
		},
		"a sudo rule": func(f *doctorFixture, _ *macDoctorState) {
			f.sudo = "User _taskto-ci-unit may run the following commands on a-host:\n    (ALL) ALL\n"
		},
		"the sudo answer is odd": func(f *doctorFixture, _ *macDoctorState) { f.sudo = "" },
		"sudo cannot run":        func(f *doctorFixture, _ *macDoctorState) { f.sudoErr = errors.New("x") },
		"the person's id":        func(f *doctorFixture, _ *macDoctorState) { f.directory.records["/Users/"+fxLogin]["UniqueID"] = "502" },
		"the person's home": func(f *doctorFixture, _ *macDoctorState) {
			f.directory.records["/Users/"+fxLogin]["NFSHomeDirectory"] = "/Users/bob"
		},
		"the person's record": func(f *doctorFixture, _ *macDoctorState) {
			f.directory.records["/Users/"+fxLogin]["GeneratedUID"] = fxUserUUID
		},
		"the person's group is the gate's": func(f *doctorFixture, s *macDoctorState) {
			s.meta.NodeGID = fxGateID
			f.directory.records["/Users/"+fxLogin]["PrimaryGroupID"] = "399"
		},
		"the person's group": func(f *doctorFixture, _ *macDoctorState) {
			f.directory.records["/Users/"+fxLogin]["PrimaryGroupID"] = "21"
		},
		"the person is gone": func(f *doctorFixture, _ *macDoctorState) { delete(f.directory.records, "/Users/"+fxLogin) },
		"the directory is silent": func(f *doctorFixture, _ *macDoctorState) {
			f.host.dscl = func(...string) ([]byte, error) { return nil, errors.New("x") }
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDoctorFixture(t)
			s := f.state()
			if err := f.host.accounts(s); err != nil {
				t.Fatalf("the baseline: %v", err)
			}
			change(f, s)
			if err := f.host.accounts(s); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

func TestASudoRuleAnswerThatLaunchctlStyleExitsWithIsStillReadAsNoRule(t *testing.T) {
	f := newDoctorFixture(t)
	s := f.state()
	f.sudo, f.sudoErr = "", &toolExit{code: 1, out: "User _taskto-ci-unit is not allowed to run sudo on a-host."}
	if err := f.host.accounts(s); err != nil {
		t.Fatal(err)
	}
}

func (f *doctorFixture) gateOwnedState() *macDoctorState {
	f.t.Helper()
	s := f.state()
	var st unix.Stat_t
	if err := unix.Stat(f.paths.state, &st); err != nil {
		f.t.Fatal(err)
	}
	s.meta.GateUID, s.meta.GateGID = st.Uid, st.Gid
	return s
}

func TestTheGateStateCheckNeedsTheGatesPrivateDirectoryKeptOutOfBackupsAndSpotlight(t *testing.T) {
	for name, change := range map[string]func(f *doctorFixture, s *macDoctorState){
		"no .noindex": func(f *doctorFixture, s *macDoctorState) {
			f.host.paths.state = strings.TrimSuffix(f.paths.state, ".noindex") + "-plain"
			if err := os.Rename(f.paths.state, f.host.paths.state); err != nil {
				t.Fatal(err)
			}
		},
		"an ancestor others can change": func(f *doctorFixture, s *macDoctorState) { f.host.protect.owner = func(uint32) bool { return false } },
		"another owner":                 func(f *doctorFixture, s *macDoctorState) { s.meta.GateUID++ },
		"mode":                          func(f *doctorFixture, s *macDoctorState) { _ = os.Chmod(f.paths.state, 0755) },
		"another group":                 func(f *doctorFixture, s *macDoctorState) { s.meta.GateGID++ },
		"a file in place of the directory": func(f *doctorFixture, s *macDoctorState) {
			_ = os.Remove(f.paths.state)
			f.write(f.paths.state, 0700, []byte("x"))
		},
		"a link": func(f *doctorFixture, s *macDoctorState) {
			real := f.paths.state + "-real"
			_ = os.Rename(f.paths.state, real)
			_ = os.Symlink(real, f.paths.state)
		},
		"not excluded from Time Machine": func(f *doctorFixture, s *macDoctorState) {
			if err := unix.Removexattr(f.paths.state, backupExclusionAttribute); err != nil {
				t.Fatal(err)
			}
		},
		"an access list on the directory": func(f *doctorFixture, s *macDoctorState) { f.acls[canonicalInstallPath(f.paths.state)] = true },
		"an access list on the credential": func(f *doctorFixture, s *macDoctorState) {
			f.write(filepath.Join(f.paths.state, gateCredentialName), 0600, []byte("x"))
			f.acls[filepath.Join(canonicalInstallPath(f.paths.state), gateCredentialName)] = true
		},
		"a credential with another mode": func(f *doctorFixture, s *macDoctorState) {
			f.write(filepath.Join(f.paths.state, gateCredentialName), 0644, []byte("x"))
		},
		"an empty credential": func(f *doctorFixture, s *macDoctorState) {
			f.write(filepath.Join(f.paths.state, gateCredentialName), 0600, nil)
		},
		"a credential that is a link": func(f *doctorFixture, s *macDoctorState) {
			f.write(filepath.Join(f.paths.state, "other"), 0600, []byte("x"))
			_ = os.Symlink(filepath.Join(f.paths.state, "other"), filepath.Join(f.paths.state, gateCredentialName))
		},
		"a credential with a second name": func(f *doctorFixture, s *macDoctorState) {
			f.write(filepath.Join(f.paths.state, "other"), 0600, []byte("x"))
			_ = os.Link(filepath.Join(f.paths.state, "other"), filepath.Join(f.paths.state, gateCredentialName))
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDoctorFixture(t)
			s := f.gateOwnedState()
			if err := f.host.gateState(s); !errors.Is(err, errDoctorNotChecked) {
				t.Fatalf("the baseline, with no credential yet: %v", err)
			}
			change(f, s)
			err := f.host.gateState(s)
			if err == nil || errors.Is(err, errDoctorNotChecked) {
				t.Fatalf("accepted: %v", err)
			}
		})
	}
}

func TestTheGateStateCheckPassesWithTheCredentialTheGateOwns(t *testing.T) {
	f := newDoctorFixture(t)
	s := f.gateOwnedState()
	f.write(filepath.Join(f.paths.state, gateCredentialName), 0600, []byte("credential"))
	if err := f.host.gateState(s); err != nil {
		t.Fatal(err)
	}
}

func TestTheLogCheckNeedsARootPrivateLogAndTheRotationEntryOfThisVersion(t *testing.T) {
	for name, change := range map[string]func(f *doctorFixture){
		"an access list":    func(f *doctorFixture) { f.acls[canonicalInstallPath(f.paths.log)] = true },
		"log mode":          func(f *doctorFixture) { _ = os.Chmod(f.paths.log, 0644) },
		"log missing":       func(f *doctorFixture) { _ = os.Remove(f.paths.log) },
		"log another owner": func(f *doctorFixture) { installOwnerUID++ },
		"log is a link": func(f *doctorFixture) {
			_ = os.Remove(f.paths.log)
			_ = os.Symlink(f.paths.newsyslog, f.paths.log)
		},
		"log has a second name": func(f *doctorFixture) { _ = os.Link(f.paths.log, f.paths.log+".copy") },
		"entry changed": func(f *doctorFixture) {
			f.write(f.paths.newsyslog, 0644, []byte("/elsewhere\t\t\t600\t5\t1000\t*\tCNJ\n"))
		},
		"entry missing": func(f *doctorFixture) { _ = os.Remove(f.paths.newsyslog) },
		"entry mode":    func(f *doctorFixture) { f.write(f.paths.newsyslog, 0666, f.paths.newsyslogBytes()) },
		"entry group":   func(f *doctorFixture) { installOwnerGID++ },
	} {
		t.Run(name, func(t *testing.T) {
			f := newDoctorFixture(t)
			if err := f.host.logAndRotation(); err != nil {
				t.Fatalf("the baseline: %v", err)
			}
			change(f)
			if err := f.host.logAndRotation(); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

func TestTheLogFileIsARegularRootsPrivateFileWithOneName(t *testing.T) {
	for name, change := range map[string]func(f *doctorFixture){
		"another owner": func(f *doctorFixture) { installOwnerUID++ },
		"a pipe": func(f *doctorFixture) {
			_ = os.Remove(f.paths.log)
			if err := unix.Mkfifo(f.paths.log, 0600); err != nil {
				t.Fatal(err)
			}
		},
		"a second name": func(f *doctorFixture) { _ = os.Link(f.paths.log, f.paths.log+".copy") },
		"mode":          func(f *doctorFixture) { _ = os.Chmod(f.paths.log, 0640) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newDoctorFixture(t)
			if err := f.host.logFile(); err != nil {
				t.Fatalf("the baseline: %v", err)
			}
			change(f)
			if err := f.host.logFile(); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

func TestEveryFunctionOfTheProductionHostIsSet(t *testing.T) {
	host := reflect.ValueOf(productionMacDoctorHost())
	for i := range host.NumField() {
		field := host.Type().Field(i)
		if host.Field(i).Kind() == reflect.Func && host.Field(i).IsNil() {
			t.Errorf("%s is not set", field.Name)
		}
	}
}

func TestTheSessionCheckSaysNotCheckedWhenNobodyIsSignedInAndFailsWhenTheNodeIsNotThere(t *testing.T) {
	f := newDoctorFixture(t)
	s := f.state()
	if err := f.host.session(s); err != nil {
		t.Fatalf("the baseline: %v", err)
	}
	target := sessionDomain(fxPersonID) + "/" + f.paths.sessionLabel()
	f.jobs[target] = "job = {\n\tstate = running\n}\n"
	if err := f.host.session(s); err == nil || errors.Is(err, errDoctorNotChecked) {
		t.Fatalf("a node with no pid: %v", err)
	}
	f.jobs[target] = f.sessionJob()
	f.running[fxSessionPID] = fxOtherHash
	if err := f.host.session(s); err == nil || errors.Is(err, errDoctorNotChecked) {
		t.Fatalf("a node of another program: %v", err)
	}
	f.running[fxSessionPID] = fxCDHash
	delete(f.jobs, target)
	if err := f.host.session(s); err == nil || errors.Is(err, errDoctorNotChecked) {
		t.Fatalf("a node that is not loaded: %v", err)
	}
	delete(f.jobs, sessionDomain(fxPersonID))
	if err := f.host.session(s); !errors.Is(err, errDoctorNotChecked) {
		t.Fatalf("nobody signed in: %v", err)
	}
	f.jobs[sessionDomain(fxPersonID)] = ""
	f.host.launchctl = func(...string) (string, error) { return "", errors.New("x") }
	if err := f.host.session(s); err == nil || errors.Is(err, errDoctorNotChecked) {
		t.Fatalf("a domain launchctl cannot read: %v", err)
	}
}

func TestTheSessionCheckNeedsTheInstalledPlistProgramAndArgumentsNotAJobOfTheSameLabel(t *testing.T) {
	installed := func(f *doctorFixture) string { return f.paths.program }
	for name, job := range map[string]func(f *doctorFixture) string{
		"another plist": func(f *doctorFixture) string {
			return sessionJobText("/Users/alice/Library/LaunchAgents/"+f.paths.sessionLabel()+".plist", installed(f), []string{installed(f), "node", "run"}, fxSessionPID)
		},
		"the daemon's plist": func(f *doctorFixture) string {
			return sessionJobText(f.paths.daemonPlist, installed(f), []string{installed(f), "node", "run"}, fxSessionPID)
		},
		"another program": func(f *doctorFixture) string {
			return sessionJobText(f.paths.sessionPlist, "/tmp/other", []string{"/tmp/other", "node", "run"}, fxSessionPID)
		},
		"other arguments": func(f *doctorFixture) string {
			return sessionJobText(f.paths.sessionPlist, installed(f), []string{installed(f), "node", "run", "--elsewhere"}, fxSessionPID)
		},
		"fewer arguments": func(f *doctorFixture) string {
			return sessionJobText(f.paths.sessionPlist, installed(f), []string{installed(f), "node"}, fxSessionPID)
		},
		"another first argument": func(f *doctorFixture) string {
			return sessionJobText(f.paths.sessionPlist, installed(f), []string{"/tmp/other", "node", "run"}, fxSessionPID)
		},
		"no arguments": func(f *doctorFixture) string {
			return "job = {\n\tstate = running\n\tpath = " + f.paths.sessionPlist + "\n\tprogram = " + installed(f) + "\n\tpid = 4343\n}\n"
		},
		"no path": func(f *doctorFixture) string {
			return "job = {\n\tstate = running\n\tprogram = " + installed(f) + "\n\targuments = {\n\t\t" + installed(f) + "\n\t\tnode\n\t\trun\n\t}\n\tpid = 4343\n}\n"
		},
		"a path that only a nested block names": func(f *doctorFixture) string {
			return "job = {\n\tstate = running\n\tprogram = " + installed(f) + "\n\targuments = {\n\t\t" + installed(f) + "\n\t\tnode\n\t\trun\n\t}\n\tinner = {\n\t\tpath = " + f.paths.sessionPlist + "\n\t}\n\tpid = 4343\n}\n"
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDoctorFixture(t)
			s := f.state()
			if err := f.host.session(s); err != nil {
				t.Fatalf("the baseline: %v", err)
			}
			f.jobs[f.host.sessionTargetOf(fxPersonID)] = job(f)
			if err := f.host.session(s); err == nil || errors.Is(err, errDoctorNotChecked) {
				t.Fatalf("accepted: %v", err)
			}
		})
	}
}

func TestTheSandboxIsOkWhenAppliedFailedWhenNotAndNotCheckedWhenNothingSaysSo(t *testing.T) {
	f := newDoctorFixture(t)
	for _, c := range []struct {
		applied, known bool
		want           error
	}{{true, true, nil}, {false, true, errDoctorCheck}, {false, false, errDoctorNotChecked}, {true, false, errDoctorNotChecked}} {
		f.host.sandbox = func() (bool, bool) { return c.applied, c.known }
		if err := f.host.sandboxApplied(); !errors.Is(err, c.want) && (err != nil || c.want != nil) {
			t.Errorf("%+v: %v", c, err)
		}
	}
}

func TestEveryRootCheckSaysNeedsAdminWithoutRootAndNeverOk(t *testing.T) {
	f := newDoctorFixture(t)
	got := f.outcomes(false)
	for _, id := range []string{"records", "service", "unit", "background-items", "program", "accounts", "gate-state", "session"} {
		if got[id] != doctorNeedsAdmin {
			t.Errorf("%s: %q", id, got[id])
		}
	}
	for _, id := range []string{"platform", "sip", "log", "sandbox", "server"} {
		if got[id] != doctorOKResult {
			t.Errorf("%s: %q", id, got[id])
		}
	}
	if got["tunnel"] != doctorNotCheckedText {
		t.Errorf("tunnel: %q", got["tunnel"])
	}
}

func TestAChecksThatNeedTheRecordsAreNotCheckedWhenTheRecordsFail(t *testing.T) {
	f := newDoctorFixture(t)
	f.meta.GateUID++
	got := f.outcomes(true)
	if got["records"] != doctorFailedResult {
		t.Fatalf("records: %q", got["records"])
	}
	for _, id := range []string{"service", "unit", "program", "accounts", "gate-state", "session"} {
		if got[id] != doctorNotCheckedText {
			t.Errorf("%s: %q", id, got[id])
		}
	}
}

func TestADisabledDaemonAndANotCheckedCheckAreNotFailuresButAFailedCheckIs(t *testing.T) {
	check := func(err error) []macDoctorCheck {
		return []macDoctorCheck{{id: "x", what: "w", fix: "f", hint: "h", run: func() error { return err }}}
	}
	for err, want := range map[error]string{nil: doctorOKResult, errDoctorDisabled: doctorDisabledResult, errDoctorNotChecked: doctorNotCheckedText, errDoctorCheck: doctorFailedResult} {
		results, failed := classifyChecks(check(err), true)
		if results[0].result != want || failed != (want == doctorFailedResult) {
			t.Errorf("%v: %q failed %v", err, results[0].result, failed)
		}
	}
	root := []macDoctorCheck{{id: "x", root: true, run: func() error { return nil }}}
	if results, failed := classifyChecks(root, false); results[0].result != doctorNeedsAdmin || failed {
		t.Errorf("%+v %v", results[0], failed)
	}
	f := newDoctorFixture(t)
	f.disabled = "disabled services = {\n\t\"" + f.paths.label + "\" => disabled\n}\n"
	f.host.root = func() bool { return true }
	results, _ := f.host.results("")
	for _, r := range results {
		if r.check.id == "background-items" && (r.result != doctorDisabledResult || r.note == "") {
			t.Errorf("%+v", r)
		}
	}
}

func TestEachFailingCheckPrintsItsOneFixedLineAndNoPathOrName(t *testing.T) {
	f := newDoctorFixture(t)
	f.host.platform = func() error { return errors.New(f.paths.nodeDir) }
	f.host.sip = func() error { return errors.New(fxLogin) }
	f.host.reach = func(string) error { return errors.New(f.paths.account) }
	f.host.sandbox = func() (bool, bool) { return false, true }
	f.host.root = func() bool { return true }
	f.signer.valid = false
	var out bytes.Buffer
	err := doctorOnMac(f.host, "https://example.invalid", false, &out)
	if !errors.Is(err, errDoctorFailed) {
		t.Fatalf("%v", err)
	}
	text := out.String()
	for _, secret := range []string{f.paths.nodeDir, f.paths.account, f.paths.label, fxLogin, fxHome, os.TempDir(), "/"} {
		if strings.Contains(text, secret) {
			t.Fatalf("the output holds %q:\n%s", secret, text)
		}
	}
	for _, want := range []string{"failed platform: ", "failed sip: ", "failed program: ", "failed sandbox: ", "failed server: "} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
	if lines := strings.Count(text, "\n"); lines != len(f.host.checks("x")) {
		t.Fatalf("%d lines:\n%s", lines, text)
	}
}

func TestTheJSONReportHasOneCodeAndResultPerCheckAndNothingElse(t *testing.T) {
	f := newDoctorFixture(t)
	f.host.root = func() bool { return false }
	f.host.sip = func() error { return errors.New(fxLogin) }
	var out bytes.Buffer
	if err := doctorOnMac(f.host, "", true, &out); !errors.Is(err, errDoctorFailed) {
		t.Fatalf("%v", err)
	}
	var report macDoctorReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.OK || len(report.Checks) != len(f.host.checks("")) {
		t.Fatalf("%v %+v", err, report)
	}
	for _, c := range report.Checks {
		if c.Code == "sip" && c.Result != doctorFailedResult {
			t.Errorf("%+v", c)
		}
	}
	if strings.Contains(out.String(), fxLogin) || strings.Count(out.String(), "\n") != 1 {
		t.Fatalf("%q", out.String())
	}
}

func TestTheClosedIDAndSudoToolsRefuseAnythingButTheirOneForm(t *testing.T) {
	for _, args := range [][]string{{}, {"-Gn"}, {"-G", "_taskto-x"}, {"-Gn", "root"}, {"-Gn", "_taskto-x", "root"}, {"-Gn", "_taskto-X"}} {
		if _, err := runIDTool(args...); !errors.Is(err, errToolRefused) {
			t.Errorf("id %q: %v", args, err)
		}
	}
	for _, args := range [][]string{{}, {"-n", "-l", "-U"}, {"-l", "-U", "x", "y"}, {"-n", "-l", "-U", "root"}, {"-n", "-l", "-U", "_taskto-x", "ls"}, {"-n", "-i", "-U", "_taskto-x"}} {
		if _, err := runSudoList(args...); !errors.Is(err, errToolRefused) {
			t.Errorf("sudo %q: %v", args, err)
		}
	}
}
