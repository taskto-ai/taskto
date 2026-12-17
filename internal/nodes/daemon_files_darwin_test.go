package nodes

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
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

func TestTheSessionPlistLoadsOnlyInTheAquaSessionAndStartsNothingByItself(t *testing.T) {
	got := string(productionDaemonPaths().sessionPlistBytes())
	for _, want := range []string{
		"<string>ai.taskto.node.session</string>", "<string>node</string>\n\t\t<string>run</string>",
		"<key>RunAtLoad</key>\n\t<false/>", "<key>LimitLoadToSessionType</key>\n\t<string>Aqua</string>",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	for _, forbidden := range []string{"KeepAlive", "EnvironmentVariables", "UserName", "@"} {
		if strings.Contains(got, forbidden) {
			t.Errorf("the session plist holds %q", forbidden)
		}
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
	if got != "/Library/Logs/taskto-node.log\t\t\t600\t5\t1000\t*\tCNJ\n" {
		t.Fatalf("%q", got)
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
	rec := p.recordServices(daemonRecord{LogMade: true})
	if err := p.createLog(); err != nil {
		t.Fatal(err)
	}
	if err := p.writeServices(); err != nil {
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
	if err := p.writeServices(); err != nil {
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
	if err := p.createLog(); err == nil {
		t.Fatal("the log was opened through a link")
	}
	if err := p.removeLog(); !errors.Is(err, errServiceChanged) {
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
	if err := p.createLog(); !errors.Is(err, errUnrecorded) {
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
	if !p.controlPresent() || !p.anythingUnrecorded() {
		t.Fatal("a control directory that is there before the install is not counted as unrecorded")
	}
	if err := p.removeStateAndControl(daemonRecord{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(p.control); err != nil {
		t.Fatal("a control directory that no record says install made was removed")
	}
	if err := p.removeStateAndControl(daemonRecord{ControlMade: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(p.control); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the recorded control directory is still there: %v", err)
	}
	if err := p.removeStateAndControl(daemonRecord{ControlMade: true}); err != nil {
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
	if err := p.removeStateAndControl(daemonRecord{ControlMade: true}); !errors.Is(err, errUntrustedInstallPath) {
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
	if err := p.removeStateAndControl(daemonRecord{ControlMade: true}); !errors.Is(err, errUntrustedInstallPath) {
		t.Fatalf("a file: %v", err)
	}
}
