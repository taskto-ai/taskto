package nodes

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func fixturePaths(t *testing.T) daemonPaths {
	t.Helper()
	dir := ownedFixture(t)
	previous := ensureInstallDirectory
	ensureInstallDirectory = func(string) error { return nil }
	t.Cleanup(func() { ensureInstallDirectory = previous })
	agents := filepath.Join(dir, "agents")
	daemons := filepath.Join(dir, "daemons")
	logs := filepath.Join(dir, "logs")
	syslog := filepath.Join(dir, "newsyslog.d")
	for _, d := range []string{agents, daemons, logs, syslog, filepath.Join(dir, "node"), filepath.Join(dir, "node", "libexec")} {
		if err := os.Mkdir(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	return daemonPaths{
		label: "taskto-ci-unit", account: "_taskto-ci-unit",
		nodeDir: filepath.Join(dir, "node"), copyDir: filepath.Join(dir, "node", "libexec"), program: filepath.Join(dir, "node", "libexec", "taskto"),
		state: filepath.Join(dir, "node-gate.noindex"), control: filepath.Join(dir, "control"),
		daemonPlist: filepath.Join(daemons, "taskto-ci-unit.plist"), sessionPlist: filepath.Join(agents, "taskto-ci-unit.session.plist"),
		log: filepath.Join(logs, "taskto-ci-unit.log"), newsyslog: filepath.Join(syslog, "taskto-ci-unit.conf"),
	}
}

func TestTheDaemonPlistIsTheFixedTemplateWithOnlyTheLabelProgramAndLogFilled(t *testing.T) {
	p := productionDaemonPaths()
	got := string(p.daemonPlistBytes())
	for _, want := range []string{
		"<key>Label</key>\n\t<string>ai.taskto.node</string>",
		"<string>/Library/Application Support/taskto/node/libexec/taskto</string>\n\t\t<string>node</string>\n\t\t<string>supervise</string>",
		"<key>RunAtLoad</key>\n\t<true/>", "<key>KeepAlive</key>\n\t<true/>", "<key>ThrottleInterval</key>\n\t<integer>10</integer>",
		"<key>UserName</key>\n\t<string>root</string>", "<key>WorkingDirectory</key>\n\t<string>/var/empty</string>",
		"<key>Umask</key>\n\t<integer>63</integer>", "<key>AbandonProcessGroup</key>\n\t<false/>",
		"<key>StandardOutPath</key>\n\t<string>/Library/Logs/taskto-node.log</string>", "<key>StandardErrorPath</key>\n\t<string>/Library/Logs/taskto-node.log</string>",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	for _, forbidden := range []string{"EnvironmentVariables", "Sockets", "WatchPaths", "@"} {
		if strings.Contains(got, forbidden) {
			t.Errorf("the daemon plist holds %q", forbidden)
		}
	}
}

func TestTheSessionPlistLoadsOnlyInTheAquaSessionAndStartsTheNodeWhenItIsBootstrapped(t *testing.T) {
	got := string(productionDaemonPaths().sessionPlistBytes())
	for _, want := range []string{
		"<string>ai.taskto.node.session</string>", "<string>node</string>\n\t\t<string>run</string>",
		"<key>RunAtLoad</key>\n\t<true/>", "<key>LimitLoadToSessionType</key>\n\t<string>Aqua</string>",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	for _, forbidden := range []string{"KeepAlive", "UserName", "@"} {
		if strings.Contains(got, forbidden) {
			t.Errorf("the session plist holds %q", forbidden)
		}
	}
}

func TestTheSessionPlistOverridesWhatTheGoRuntimeReadsBeforeTheNodeRunsAnyCode(t *testing.T) {
	got := string(productionDaemonPaths().sessionPlistBytes())
	for _, name := range []string{"GOCOVERDIR", "GODEBUG", "GOGC", "GOMAXPROCS", "GOMEMLIMIT", "GOTRACEBACK"} {
		if !strings.Contains(got, "<key>"+name+"</key>\n\t\t<string></string>") {
			t.Errorf("%s is not set to nothing:\n%s", name, got)
		}
	}
	if !strings.Contains(got, "<key>PATH</key>\n\t\t<string>"+nodeSessionPath+"</string>") {
		t.Errorf("no fixed PATH:\n%s", got)
	}
}

func TestAPathWithMarkupCannotBreakOutOfAPlistString(t *testing.T) {
	p := productionDaemonPaths()
	p.program = `/x</string><key>UserName</key><string>evil`
	got := string(p.daemonPlistBytes())
	if strings.Count(got, "<key>UserName</key>") != 1 || !strings.Contains(got, "&lt;/string&gt;") {
		t.Fatalf("not escaped:\n%s", got)
	}
}

func TestTheLogRotationEntryNamesTheLogAndKeepsItPrivate(t *testing.T) {
	got := string(productionDaemonPaths().newsyslogBytes())
	if got != "/Library/Logs/taskto-node.log\t\t\t600\t5\t1000\t*\tCJN\n" {
		t.Fatalf("%q", got)
	}
	if fields := strings.Fields(got); len(fields) != 6 || !strings.Contains(fields[5], "N") {
		t.Fatal("the entry does not tell newsyslog to signal no process")
	}
}

func TestTheGateStateDirectoryNameKeepsSpotlightOut(t *testing.T) {
	if !strings.HasSuffix(GateStatePath, ".noindex") || !strings.HasSuffix(productionDaemonPaths().state, ".noindex") {
		t.Fatal("the gate state's name does not end in .noindex")
	}
	p := fixturePaths(t)
	p.state = strings.TrimSuffix(p.state, ".noindex")
	if err := p.prepareState(); err == nil || !strings.Contains(err.Error(), ".noindex") {
		t.Fatalf("got %v", err)
	}
}

func TestServicesAreWrittenWithTheirModesAndRemovedOnlyWhenTheyAreWhatWasWritten(t *testing.T) {
	p := fixturePaths(t)
	rec := p.recordServices(daemonRecord{Log: madeMade})
	if err := p.createLog(false); err != nil {
		t.Fatal(err)
	}
	if err := p.writeServices(rec); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		path string
		mode uint16
		hash string
		data []byte
	}{
		{p.daemonPlist, 0644, rec.DaemonPlist, p.daemonPlistBytes()},
		{p.sessionPlist, 0644, rec.SessionPlist, p.sessionPlistBytes()},
		{p.newsyslog, 0644, rec.NewsyslogFile, p.newsyslogBytes()},
		{p.log, 0600, "", nil},
	} {
		var st unix.Stat_t
		if err := unix.Lstat(c.path, &st); err != nil || st.Mode&0777 != c.mode || st.Mode&unix.S_IFMT != unix.S_IFREG {
			t.Fatalf("%s: %v %o", c.path, err, st.Mode)
		}
		if c.data != nil {
			if got, _ := os.ReadFile(c.path); !bytes.Equal(got, c.data) || c.hash != sha256Hex(c.data) {
				t.Fatalf("%s holds %q, record %q", c.path, got, c.hash)
			}
		}
	}
	if err := p.writeServices(rec); err != nil {
		t.Fatalf("the second write: %v", err)
	}
	if err := p.recordServices(rec); err != rec {
		t.Fatal("the recorded hashes change between runs")
	}
	var err error
	if err = os.WriteFile(p.sessionPlist, []byte("changed"), 0644); err != nil {
		t.Fatal(err)
	}
	if err = p.removeServices(rec); !errors.Is(err, errServiceChanged) {
		t.Fatalf("got %v", err)
	}
	if _, err = os.Lstat(p.sessionPlist); err != nil {
		t.Fatal("a changed file was removed")
	}
	if err = os.WriteFile(p.sessionPlist, p.sessionPlistBytes(), 0644); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = p.removeServices(rec); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{p.daemonPlist, p.sessionPlist, p.newsyslog, p.log} {
		if _, err = os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: %v", path, err)
		}
	}
}

func TestAFileThatNoRecordNamesIsNeverRemoved(t *testing.T) {
	p := fixturePaths(t)
	if err := os.WriteFile(p.daemonPlist, []byte("someone else's"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := p.removeServices(daemonRecord{}); !errors.Is(err, errServiceChanged) {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Lstat(p.daemonPlist); err != nil {
		t.Fatal("a file with no recorded hash was removed")
	}
}

func TestALogThatIsALinkIsNotCreatedThroughOrRemoved(t *testing.T) {
	p := fixturePaths(t)
	target := filepath.Join(filepath.Dir(p.log), "target")
	if err := os.WriteFile(target, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p.log); err != nil {
		t.Fatal(err)
	}
	for _, claim := range []bool{false, true} {
		if err := p.createLog(claim); err == nil {
			t.Fatal("the log was opened through a link")
		}
	}
	if err := p.removeLog(true); !errors.Is(err, errServiceChanged) {
		t.Fatalf("got %v", err)
	}
	if got, _ := os.ReadFile(target); string(got) != "keep" {
		t.Fatal("the link's target changed")
	}
}

func TestTheGateStateHoldsNoFileOfTheGatesUIDBeforeItsAccountIsRemoved(t *testing.T) {
	dir := ownedFixture(t)
	state := filepath.Join(dir, "state")
	var owner unix.Stat_t
	if err := unix.Stat(dir, &owner); err != nil {
		t.Fatal(err)
	}
	uid := owner.Uid
	if err := noFilesOfUID(state, uid); err != nil {
		t.Fatalf("a missing state: %v", err)
	}
	nested := filepath.Join(state, "a", "b")
	if err := os.MkdirAll(nested, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "credential"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := noFilesOfUID(state, uid); !errors.Is(err, errStateHasUID) {
		t.Fatalf("a nested file of the uid: %v", err)
	}
	if err := noFilesOfUID(state, uid+1000); err != nil {
		t.Fatalf("a state of other owners: %v", err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(state, "link")); err != nil {
		t.Fatal(err)
	}
	if err := noFilesOfUID(state, uid+1000); err != nil {
		t.Fatalf("a link is looked at, not followed: %v", err)
	}
}

func TestTheAccountRemovalChecksTheStateBeforeItDeletesAnything(t *testing.T) {
	d, fake, _ := fakeAccounts(t)
	if _, err := d.makeGateAccount(); err != nil {
		t.Fatal(err)
	}
	refused := errors.New("a file of the gate is left")
	var seen uint32
	d.beforeRemoval = func(uid uint32) error {
		seen = uid
		return refused
	}
	if err := d.uninstall(); !errors.Is(err, refused) {
		t.Fatalf("got %v", err)
	}
	if seen < idRangeLow || seen > idRangeHigh {
		t.Fatalf("the check was given %d", seen)
	}
	if fake.records["/Users/"+d.account] == nil || fake.records["/Groups/"+d.account] == nil {
		t.Fatal("an account was removed although the state check failed")
	}
	if _, found, _ := d.intent(); !found {
		t.Fatal("the install record was removed")
	}
	d.beforeRemoval = nil
	if err := d.uninstall(); err != nil {
		t.Fatal(err)
	}
}

func TestTheProtectedInstallRefusesAnAccountThatHasAUserModeNode(t *testing.T) {
	for _, artifact := range []string{
		"Library/LaunchAgents/ai.taskto.node.plist",
		"Library/Application Support/taskto/node/bin/taskto",
		"Library/Application Support/taskto/node/credential",
	} {
		home := t.TempDir()
		if err := userModeInstalled(home); err != nil {
			t.Fatalf("a clean home: %v", err)
		}
		path := filepath.Join(home, artifact)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := userModeInstalled(home); !errors.Is(err, errUserModeInstalled) {
			t.Errorf("%s: %v", artifact, err)
		}
	}
}

func TestALogThatWasThereBeforeTheInstallIsNeitherTakenOverNorRemoved(t *testing.T) {
	p := fixturePaths(t)
	if err := os.WriteFile(p.log, []byte("someone else's"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p.log, 0644); err != nil {
		t.Fatal(err)
	}
	if err := p.createLog(false); !errors.Is(err, errUnrecorded) {
		t.Fatalf("got %v", err)
	}
	var st unix.Stat_t
	if err := unix.Lstat(p.log, &st); err != nil || st.Mode&0777 != 0644 {
		t.Fatalf("the log's mode changed: %v %o", err, st.Mode)
	}
	if got, _ := os.ReadFile(p.log); string(got) != "someone else's" {
		t.Fatalf("the log holds %q", got)
	}
	rec := p.recordServices(daemonRecord{})
	if err := p.removeServices(rec); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(p.log); err != nil {
		t.Fatal("a log that no record says install made was removed")
	}
	if !p.anythingUnrecorded() {
		t.Fatal("a log that is there before the install is not counted as unrecorded")
	}
}

func TestTheControlDirectoryIsRemovedOnlyWhenTheRecordSaysInstallMadeIt(t *testing.T) {
	p := fixturePaths(t)
	if err := os.Mkdir(p.control, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.control, "socket"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if !presentOnDisk(p.control) || !p.anythingUnrecorded() {
		t.Fatal("a control directory that is there before the install is not counted as unrecorded")
	}
	if err := p.removeStateAndControl(daemonRecord{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(p.control); err != nil {
		t.Fatal("a control directory that no record says install made was removed")
	}
	if err := p.removeStateAndControl(daemonRecord{Control: madeExpected}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(p.control); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the recorded control directory is still there: %v", err)
	}
	if err := p.removeStateAndControl(daemonRecord{Control: madeExpected}); err != nil {
		t.Fatalf("the second removal: %v", err)
	}
}

func TestARecordedControlPathThatIsNotADirectoryOfRootsIsLeftAlone(t *testing.T) {
	p := fixturePaths(t)
	target := filepath.Join(filepath.Dir(p.control), "target")
	if err := os.Mkdir(target, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p.control); err != nil {
		t.Fatal(err)
	}
	if err := p.removeStateAndControl(daemonRecord{Control: madeExpected}); !errors.Is(err, errUntrustedInstallPath) {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Lstat(target); err != nil {
		t.Fatal("the link's target was removed")
	}
	if err := os.Remove(p.control); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.control, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := p.removeStateAndControl(daemonRecord{Control: madeExpected}); !errors.Is(err, errUntrustedInstallPath) {
		t.Fatalf("a file: %v", err)
	}
}

func TestALogTheRecordSaysWasBeingCreatedIsClaimedOnlyWhenItIsARootFileAndRemovedButItsRotationsAreKept(t *testing.T) {
	p := fixturePaths(t)
	if err := os.WriteFile(p.log, []byte("written before the crash"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := p.createLog(true); err != nil {
		t.Fatalf("a log of the install's owner: %v", err)
	}
	var st unix.Stat_t
	if err := unix.Lstat(p.log, &st); err != nil || st.Mode&0777 != 0600 {
		t.Fatalf("the claimed log's mode: %v %o", err, st.Mode)
	}
	if got, _ := os.ReadFile(p.log); string(got) != "written before the crash" {
		t.Fatalf("the claimed log was truncated: %q", got)
	}
	for _, name := range []string{"0", "3"} {
		if err := os.WriteFile(p.log+"."+name+".bz2", []byte("old"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.removeServices(p.recordServices(daemonRecord{Log: madeCreating})); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(p.log); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the claimed log: %v", err)
	}
	for _, path := range []string{p.log + ".0.bz2", p.log + ".3.bz2"} {
		if _, err := os.Lstat(path); err != nil {
			t.Fatalf("a rotation of a log the record says was only being created was removed: %v", err)
		}
	}
}

func TestRotatedLogsAreRemovedOnlyWhenTheRecordSaysTheLogWasMadeAndTheInstallWroteTheRotationEntry(t *testing.T) {
	for _, c := range []struct {
		name      string
		log       string
		writeConf bool
		removed   bool
	}{
		{"made and written", madeMade, true, true},
		{"made, entry never written", madeMade, false, false},
		{"being created, entry written", madeCreating, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := fixturePaths(t)
			rec := p.recordServices(daemonRecord{Log: c.log})
			if err := p.createLog(false); err != nil {
				t.Fatal(err)
			}
			if c.writeConf {
				if err := installRootFile(filepath.Dir(p.newsyslog), filepath.Base(p.newsyslog), plistMode, bytes.NewReader(p.newsyslogBytes())); err != nil {
					t.Fatal(err)
				}
			}
			archives := []string{p.log + ".0.bz2", p.log + ".4.bz2"}
			for _, archive := range archives {
				if err := os.WriteFile(archive, []byte("older"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := p.removeServices(rec); err != nil {
				t.Fatal(err)
			}
			for _, path := range append([]string{p.newsyslog}, archives...) {
				_, err := os.Lstat(path)
				if gone := errors.Is(err, os.ErrNotExist); gone != (c.removed || path == p.newsyslog) {
					t.Fatalf("%s: %v", path, err)
				}
			}
			if _, err := os.Lstat(p.log); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the log the install made: %v", err)
			}
		})
	}
}

func TestALogThatIsNotARootFileIsNotClaimedEvenWhenTheRecordExpectsOne(t *testing.T) {
	p := fixturePaths(t)
	if err := os.WriteFile(p.log, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	installOwnerUID++
	t.Cleanup(func() { installOwnerUID-- })
	if err := p.createLog(true); !errors.Is(err, errUntrustedInstallPath) {
		t.Fatalf("got %v", err)
	}
	if err := p.removeLog(true); !errors.Is(err, errServiceChanged) {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Lstat(p.log); err != nil {
		t.Fatal("a log of another owner was removed")
	}
}

func TestARotatedLogThatIsALinkIsLeftAndSaid(t *testing.T) {
	p := fixturePaths(t)
	target := filepath.Join(filepath.Dir(p.log), "target")
	if err := os.WriteFile(target, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p.log+".1.bz2"); err != nil {
		t.Fatal(err)
	}
	rec := p.recordServices(daemonRecord{Log: madeMade})
	if err := installRootFile(filepath.Dir(p.newsyslog), filepath.Base(p.newsyslog), plistMode, bytes.NewReader(p.newsyslogBytes())); err != nil {
		t.Fatal(err)
	}
	if err := p.removeServices(rec); !errors.Is(err, errServiceChanged) {
		t.Fatalf("got %v", err)
	}
	if got, _ := os.ReadFile(target); string(got) != "keep" {
		t.Fatal("the link's target changed")
	}
}

func TestTheGateStateIsRemovedOnlyWhenTheRecordSaysInstallMadeIt(t *testing.T) {
	p := fixturePaths(t)
	if err := os.MkdirAll(filepath.Join(p.state, "inner"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.state, "inner", "kept"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if !p.anythingUnrecorded() {
		t.Fatal("a state directory that is there before the install is not counted as unrecorded")
	}
	if err := p.removeStateAndControl(daemonRecord{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(p.state, "inner", "kept")); err != nil {
		t.Fatal("a state directory that no record says install made was removed")
	}
	for range 2 {
		if err := p.removeStateAndControl(daemonRecord{StateDir: madeCreating}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Lstat(p.state); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the recorded state directory is still there: %v", err)
	}
}

func TestARecordedStatePathThatIsALinkOrOfAnotherOwnerIsLeftAlone(t *testing.T) {
	p := fixturePaths(t)
	target := filepath.Join(filepath.Dir(p.state), "target")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p.state); err != nil {
		t.Fatal(err)
	}
	if err := p.removeStateAndControl(daemonRecord{StateDir: madeMade}); !errors.Is(err, errUntrustedInstallPath) {
		t.Fatalf("a link: %v", err)
	}
	if _, err := os.Lstat(target); err != nil {
		t.Fatal("the link's target was removed")
	}
	if err := os.Remove(p.state); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p.state, 0700); err != nil {
		t.Fatal(err)
	}
	installOwnerUID += 1000
	t.Cleanup(func() { installOwnerUID -= 1000 })
	if err := p.removeStateAndControl(daemonRecord{StateDir: madeMade}); !errors.Is(err, errUntrustedInstallPath) {
		t.Fatalf("another owner: %v", err)
	}
	if _, err := os.Lstat(p.state); err != nil {
		t.Fatal("a directory of another owner was removed")
	}
}

func TestTheSupervisorMetadataIsRemovedOnlyWhenTheRecordSaysInstallMadeIt(t *testing.T) {
	p := fixturePaths(t)
	if err := os.WriteFile(p.metadata(), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if !p.anythingUnrecorded() {
		t.Fatal("a metadata file that is there before the install is not counted as unrecorded")
	}
	if err := p.removeMetadata(daemonRecord{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(p.metadata()); err != nil {
		t.Fatal("a file that no record says install made was removed")
	}
	for range 2 {
		if err := p.removeMetadata(daemonRecord{Metadata: madeCreating}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Lstat(p.metadata()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the recorded file is still there: %v", err)
	}
	if err := os.Symlink("/etc/passwd", p.metadata()); err != nil {
		t.Fatal(err)
	}
	if err := p.removeMetadata(daemonRecord{Metadata: madeMade}); !errors.Is(err, errUntrustedInstallPath) {
		t.Fatalf("a link: %v", err)
	}
}

func TestStagingFilesOfTheInstallerAreRemovedFromEveryDirectoryItWritesAndNothingElse(t *testing.T) {
	p := fixturePaths(t)
	dirs := p.stagingDirectories()
	for _, dir := range dirs {
		for _, name := range []string{installStagingPrefix + "one", "keep-me"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	for range 2 {
		if err := p.removeStaging(); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range dirs {
		if _, err := os.Lstat(filepath.Join(dir, installStagingPrefix+"one")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: %v", dir, err)
		}
		if _, err := os.Lstat(filepath.Join(dir, "keep-me")); err != nil {
			t.Fatalf("a file that is not staging was removed from %s", dir)
		}
	}
}

func TestAStagingNameThatIsALinkOrADirectoryIsReportedAndLeftAlone(t *testing.T) {
	p := fixturePaths(t)
	target := filepath.Join(filepath.Dir(p.nodeDir), "target")
	if err := os.WriteFile(target, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(p.nodeDir, installStagingPrefix+"link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(p.nodeDir, installStagingPrefix+"dir"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := p.removeStaging(); !errors.Is(err, errUntrustedInstallPath) {
		t.Fatalf("got %v", err)
	}
	if got, _ := os.ReadFile(target); string(got) != "keep" {
		t.Fatal("a link's target changed")
	}
}

func TestTheNodeDirectoryIsRemovedWhenEmptyAndAnErrorWhenSomethingKeepsIt(t *testing.T) {
	p := fixturePaths(t)
	foreign := filepath.Join(p.nodeDir, "someone-elses")
	if err := os.WriteFile(foreign, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := p.removeInstallDirectories(); !errors.Is(err, errNodeDirLeft) {
		t.Fatalf("a directory that still holds a file: %v", err)
	}
	if _, err := os.Lstat(p.nodeDir); err != nil {
		t.Fatal("the node directory was removed with a file in it")
	}
	if err := os.Remove(foreign); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := p.removeInstallDirectories(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Lstat(p.nodeDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the node directory is still there: %v", err)
	}
}

func TestTheSessionPlistIsKeptInTheNodesRootDirectoryAndNotWhereLaunchdLoadsItForEveryUser(t *testing.T) {
	p := productionDaemonPaths()
	if filepath.Dir(p.sessionPlist) != p.nodeDir || strings.Contains(p.sessionPlist, "LaunchAgents") {
		t.Fatalf("the session plist is at %s", p.sessionPlist)
	}
	for _, scanned := range []string{"/Library/LaunchAgents", "/Library/LaunchDaemons", "/System/Library"} {
		if strings.HasPrefix(p.sessionPlist, scanned+"/") {
			t.Fatalf("launchd scans %s", scanned)
		}
	}
}

func TestEveryInstallerTemporaryFileIsNamedWithTheStagingPrefix(t *testing.T) {
	name, err := newStagingName()
	if err != nil || !strings.HasPrefix(name, installStagingPrefix) {
		t.Fatalf("%q %v", name, err)
	}
	for _, file := range []string{"install_files_unix.go", "record_file_darwin.go", "supervisor_install_unix.go"} {
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, literal := range []string{`".supervisor-"`, `".replace-"`, `".install-"`} {
			if strings.Contains(string(source), literal) {
				t.Errorf("%s names a temporary file %s that the uninstall does not know", file, literal)
			}
		}
		if file != "install_files_unix.go" && !strings.Contains(string(source), "newStagingName()") {
			t.Errorf("%s does not name its temporary file with newStagingName", file)
		}
	}
}

func TestAStagingNameLinkedToTheFinalRecordIsUnlinkedAndTheRecordIsKept(t *testing.T) {
	p := fixturePaths(t)
	if err := os.WriteFile(p.metadata(), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(p.nodeDir, installStagingPrefix+"linked")
	if err := os.Link(p.metadata(), staging); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := p.removeStaging(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Lstat(staging); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the staging name is still there: %v", err)
	}
	var st unix.Stat_t
	if err := unix.Lstat(p.metadata(), &st); err != nil || st.Nlink != 1 {
		t.Fatalf("the record: %v %d", err, st.Nlink)
	}
	if got, _ := os.ReadFile(p.metadata()); string(got) != "{}" {
		t.Fatalf("the record holds %q", got)
	}
}

func TestAStagingNameWithAnotherLinkThanTheFinalRecordIsReportedAndLeftAlone(t *testing.T) {
	p := fixturePaths(t)
	if err := os.WriteFile(p.metadata(), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(p.nodeDir, "someone-elses")
	if err := os.WriteFile(other, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(p.nodeDir, installStagingPrefix+"foreign")
	if err := os.Link(other, staging); err != nil {
		t.Fatal(err)
	}
	if err := p.removeStaging(); !errors.Is(err, errUntrustedInstallPath) {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Lstat(staging); err != nil {
		t.Fatal("a staging name that is linked to a file the install does not know was removed")
	}
	third := filepath.Join(p.nodeDir, installStagingPrefix+"third")
	if err := os.Link(other, third); err != nil {
		t.Fatal(err)
	}
	if err := p.removeStaging(); !errors.Is(err, errUntrustedInstallPath) {
		t.Fatalf("three links: %v", err)
	}
}

func TestAnUninstallWithTheTwoLinksOfAnInterruptedPublishRemovesTheRecordAndBothNames(t *testing.T) {
	p := fixturePaths(t)
	if err := os.WriteFile(p.metadata(), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(p.metadata(), filepath.Join(p.nodeDir, installStagingPrefix+"linked")); err != nil {
		t.Fatal(err)
	}
	f, h := newFakeDaemon(t)
	f.hasRecord, f.record = true, daemonRecord{Metadata: madeMade}
	h.cleanStaging, h.removeRecords = p.removeStaging, p.removeMetadata
	if err := uninstallDaemonOn(h); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{p.metadata(), filepath.Join(p.nodeDir, installStagingPrefix+"linked")} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: %v", path, err)
		}
	}
}

func TestAServiceFileThatNoRecordedHashMatchesIsRefusedAndKeptAndARecordedOneIsReplaced(t *testing.T) {
	p := fixturePaths(t)
	rec := p.recordServices(daemonRecord{})
	if err := os.WriteFile(p.sessionPlist, []byte("someone else's"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := p.writeServices(rec); !errors.Is(err, errUnrecorded) {
		t.Fatalf("got %v", err)
	}
	if got, _ := os.ReadFile(p.sessionPlist); string(got) != "someone else's" {
		t.Fatalf("a file that no recorded hash matches was replaced: %q", got)
	}
	if err := p.writeServices(daemonRecord{}); !errors.Is(err, errUnrecorded) {
		t.Fatalf("with no hashes recorded: %v", err)
	}
	if err := os.WriteFile(p.sessionPlist, p.sessionPlistBytes(), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p.sessionPlist, 0600); err != nil {
		t.Fatal(err)
	}
	if err := p.writeServices(rec); err != nil {
		t.Fatalf("a file with the recorded hash: %v", err)
	}
	var st unix.Stat_t
	if err := unix.Lstat(p.sessionPlist, &st); err != nil || st.Mode&0777 != plistMode {
		t.Fatalf("the recorded file was not rewritten: %v %o", err, st.Mode)
	}
}

func TestANewRootFileIsPublishedWithoutReplacingAnythingThatAppearedFirst(t *testing.T) {
	p := fixturePaths(t)
	dir, name := filepath.Dir(p.daemonPlist), filepath.Base(p.daemonPlist)
	if err := installNewRootFile(dir, name, plistMode, bytes.NewReader([]byte("first"))); err != nil {
		t.Fatal(err)
	}
	if err := installNewRootFile(dir, name, plistMode, bytes.NewReader([]byte("second"))); !errors.Is(err, unix.EEXIST) {
		t.Fatalf("got %v", err)
	}
	if got, _ := os.ReadFile(p.daemonPlist); string(got) != "first" {
		t.Fatalf("the file holds %q", got)
	}
	if left := names(t, dir); len(left) != 1 {
		t.Fatalf("left behind %v", left)
	}
}

func TestAFileDigestIsReadInFullBeyondAMegabyte(t *testing.T) {
	p := fixturePaths(t)
	big := bytes.Repeat([]byte("x"), 3<<20)
	if err := os.WriteFile(filepath.Join(p.nodeDir, "big"), big, 0600); err != nil {
		t.Fatal(err)
	}
	got, found, err := fileDigest(p.nodeDir, "big")
	if err != nil || !found || got != sha256Hex(big) {
		t.Fatalf("%q %v %v", got, found, err)
	}
}

func TestALogIsNotCreatedWhileRotatedArchivesTheInstallCannotOwnExist(t *testing.T) {
	for _, claim := range []bool{false, true} {
		p := fixturePaths(t)
		archive := p.log + ".2.bz2"
		if err := os.WriteFile(archive, []byte("older"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := p.createLog(claim); !errors.Is(err, errUnrecorded) {
			t.Fatalf("claim %v: got %v", claim, err)
		}
		if _, err := os.Lstat(p.log); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("claim %v: the log was created: %v", claim, err)
		}
		if got, err := os.ReadFile(archive); err != nil || string(got) != "older" {
			t.Fatalf("claim %v: the archive: %q %v", claim, got, err)
		}
	}
}

func TestTheGateRuntimeDirectoryIsRemovedWithItsLockAndSocketOnlyWhenTheRecordExpectedIt(t *testing.T) {
	p := fixturePaths(t)
	p.gateRuntime = filepath.Join(filepath.Dir(p.control), "taskto-gate")
	if err := os.Mkdir(p.gateRuntime, 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{gateLinkLock, gateLinkSocket} {
		if err := os.WriteFile(filepath.Join(p.gateRuntime, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if !p.anythingUnrecorded() {
		t.Fatal("a gate runtime directory that is there before the install is not counted as unrecorded")
	}
	if err := p.removeStateAndControl(daemonRecord{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(p.gateRuntime); err != nil {
		t.Fatal("a gate runtime directory that no record says the install expected was removed")
	}
	if err := p.removeStateAndControl(daemonRecord{GateRuntime: madeExpected}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(p.gateRuntime); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the recorded gate runtime directory is still there: %v", err)
	}
	if err := p.removeStateAndControl(daemonRecord{GateRuntime: madeExpected}); err != nil {
		t.Fatalf("the second removal: %v", err)
	}
}

func TestARecordedGateRuntimePathThatIsALinkOrAFileOrOfAnotherOwnerIsLeftAlone(t *testing.T) {
	p := fixturePaths(t)
	p.gateRuntime = filepath.Join(filepath.Dir(p.control), "taskto-gate")
	target := filepath.Join(filepath.Dir(p.control), "target")
	if err := os.Mkdir(target, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p.gateRuntime); err != nil {
		t.Fatal(err)
	}
	if err := p.removeGateRuntime(daemonRecord{GateRuntime: madeExpected}); !errors.Is(err, errUntrustedInstallPath) {
		t.Fatalf("a link: %v", err)
	}
	if _, err := os.Lstat(target); err != nil {
		t.Fatal("the link's target was removed")
	}
	if err := os.Remove(p.gateRuntime); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p.gateRuntime, 0755); err != nil {
		t.Fatal(err)
	}
	installOwnerUID += 1000
	t.Cleanup(func() { installOwnerUID -= 1000 })
	if err := p.removeGateRuntime(daemonRecord{GateRuntime: madeExpected}); !errors.Is(err, errUntrustedInstallPath) {
		t.Fatalf("a directory of another owner: %v", err)
	}
}

func TestTheGateRuntimeDirectoryIsRemovedBeforeTheGatesAccountIs(t *testing.T) {
	f, h := installedFake(t)
	if err := uninstallDaemonOn(h); err != nil {
		t.Fatal(err)
	}
	state, accounts := slices.Index(f.calls, "remove-state"), slices.Index(f.calls, "remove-accounts")
	if state < 0 || accounts < state || f.removed.GateRuntime != madeExpected {
		t.Fatalf("%v %+v", f.calls, f.removed)
	}
}

func TestAServiceFileIsReplacedOnlyWhenItIsTheRecordedOrThePriorRecordedOne(t *testing.T) {
	p := fixturePaths(t)
	file := p.serviceFiles()[1]
	if err := os.MkdirAll(filepath.Dir(file.path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file.path, []byte("older"), 0o644); err != nil {
		t.Fatal(err)
	}
	older := sha256Hex([]byte("older"))
	if err := publishServiceFile(file, sha256Hex(file.data), ""); !errors.Is(err, errUnrecorded) {
		t.Fatalf("a file of neither hash: %v", err)
	}
	if err := publishServiceFile(file, sha256Hex(file.data), older); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(file.path); !bytes.Equal(got, file.data) {
		t.Fatalf("%q", got)
	}
	if err := publishServiceFile(file, sha256Hex(file.data), older); err != nil {
		t.Fatalf("a retry once the file is the new one: %v", err)
	}
}
