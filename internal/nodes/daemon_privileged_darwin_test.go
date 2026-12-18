package nodes

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type ciDaemon struct {
	t       *testing.T
	login   string
	person  directoryPerson
	paths   daemonPaths
	host    daemonHost
	program string
	one     string
	two     string
	out     bytes.Buffer
}

func fakeNodeProgram(t *testing.T, variable string) string {
	t.Helper()
	path := os.Getenv(variable)
	if path == "" || !filepath.IsAbs(path) {
		t.Fatalf("the privileged job must set %s to a built fake node program", variable)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	return path
}

func newCIDaemon(t *testing.T) *ciDaemon {
	t.Helper()
	requirePrivileged(t)
	login := os.Getenv("SUDO_USER")
	if login == "" {
		t.Fatal("the privileged job must run this test through sudo, so the person is SUDO_USER")
	}
	var random [4]byte
	if _, err := rand.Read(random[:]); err != nil {
		t.Fatal(err)
	}
	id := hex.EncodeToString(random[:])
	root := "/Library/taskto-ci-" + id
	name := "taskto-ci-" + id
	d := &ciDaemon{t: t, login: login, one: fakeNodeProgram(t, "TASKTO_FAKE_NODE_ONE"), two: fakeNodeProgram(t, "TASKTO_FAKE_NODE_TWO")}
	d.program = d.one
	d.paths = daemonPaths{
		label: name, account: "_" + name, nodeDir: root + "/node", copyDir: root + "/node/libexec", program: root + "/node/libexec/taskto",
		state: root + "/node-gate.noindex", control: "/private/var/run/" + name + "-control",
		daemonPlist: "/Library/LaunchDaemons/" + name + ".plist", sessionPlist: root + "/node/" + name + ".session.plist",
		log: "/Library/Logs/" + name + ".log", newsyslog: "/etc/newsyslog.d/" + name + ".conf",
	}
	person, err := (directoryAccounts{run: runDscl}).lookupPerson(login)
	if err != nil {
		t.Fatal(err)
	}
	d.person = person
	removeCIRecords(t, "/Users/"+d.paths.account, "/Groups/"+d.paths.account)
	t.Cleanup(func() {
		_, _ = runLaunchctl("bootout", sessionDomain(person.UID)+"/"+d.paths.sessionLabel())
		_, _ = runLaunchctl("bootout", "system/"+d.paths.label)
		for _, path := range []string{d.paths.daemonPlist, d.paths.sessionPlist, d.paths.log, d.paths.newsyslog} {
			_ = os.Remove(path)
		}
		rotated, _ := filepath.Glob(d.paths.log + ".*")
		for _, path := range rotated {
			_ = os.Remove(path)
		}
		_ = os.RemoveAll(root)
	})
	d.host = newDaemonHost(d.paths, "v1.0.0", &d.out)
	d.host.terminal = func() bool { return true }
	d.host.sip = func() error { return nil }
	d.host.stage = func() (stagedProgram, error) {
		src, err := os.Open(d.program)
		if err != nil {
			return stagedProgram{}, err
		}
		defer func() { _ = src.Close() }()
		return d.paths.stageProgram(runCodesign, src)
	}
	d.host.wait = daemonWait{attempts: 150, interval: 200 * time.Millisecond, sleep: time.Sleep}
	return d
}

func (d *ciDaemon) install() error { return installDaemonOn(d.host, d.login) }

func (d *ciDaemon) record() daemonRecord {
	d.t.Helper()
	rec, found, err := d.paths.loadRecord()
	if err != nil || !found {
		d.t.Fatalf("the install record: %v %v", found, err)
	}
	return rec
}

func (d *ciDaemon) job(target string) (int, string) {
	d.t.Helper()
	printed, there, err := d.host.launchctl.loaded(target)
	if err != nil || !there {
		d.t.Fatalf("%s is not loaded: %v", target, err)
	}
	pid, ok := systemJobProcess(printed)
	if !ok {
		d.t.Fatalf("%s does not run:\n%s", target, printed)
	}
	hash, err := inspectRunningProgram(pid)
	if err != nil {
		d.t.Fatalf("%s: %v", target, err)
	}
	return pid, hash
}

func (d *ciDaemon) requireNoJob(target string) {
	d.t.Helper()
	if _, there, err := d.host.launchctl.loaded(target); err != nil || there {
		d.t.Fatalf("%s is still loaded: %v", target, err)
	}
}

func requireFile(t *testing.T, path string, mode uint16, want []byte) {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	if st.Uid != 0 || st.Gid != 0 || st.Mode&07777 != mode || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 {
		t.Fatalf("%s: uid %d gid %d mode %o", path, st.Uid, st.Gid, st.Mode)
	}
	if want != nil {
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s holds %q", path, got)
		}
	}
}

func (d *ciDaemon) requireInstalled() daemonRecord {
	d.t.Helper()
	rec := d.record()
	if rec.Phase != phaseLoaded || rec.Label != d.paths.label || rec.PersonUID != d.person.UID {
		d.t.Fatalf("record %+v", rec)
	}
	requireFile(d.t, d.paths.daemonPlist, 0644, d.paths.daemonPlistBytes())
	requireFile(d.t, d.paths.sessionPlist, 0644, d.paths.sessionPlistBytes())
	if _, err := os.Lstat("/Library/LaunchAgents/" + d.paths.sessionLabel() + ".plist"); !errors.Is(err, os.ErrNotExist) {
		d.t.Fatalf("the session plist is in a directory launchd loads for every user: %v", err)
	}
	requireFile(d.t, d.paths.newsyslog, 0644, d.paths.newsyslogBytes())
	requireFile(d.t, d.paths.log, 0600, nil)
	requireFile(d.t, d.paths.program, 0755, nil)
	sig, err := inspectProgram(runCodesign, d.paths.program)
	if err != nil || sig.check() != nil || sig.cdhash != rec.CDHash {
		d.t.Fatalf("the copy's signature %+v %v, record %q", sig, err, rec.CDHash)
	}
	meta, err := readSupervisorMetadataAt(d.paths.metadata())
	if err != nil || meta.NodeUID != d.person.UID || meta.NodeHome != d.person.Home {
		d.t.Fatalf("supervisor metadata %+v %v", meta, err)
	}
	var st unix.Stat_t
	if err = unix.Lstat(d.paths.state, &st); err != nil || st.Uid != meta.GateUID || st.Gid != meta.GateGID || st.Mode&07777 != 0700 || st.Mode&unix.S_IFMT != unix.S_IFDIR {
		d.t.Fatalf("the gate state: %v uid %d gid %d mode %o", err, st.Uid, st.Gid, st.Mode)
	}
	if !strings.HasSuffix(d.paths.state, ".noindex") {
		d.t.Fatal("the gate state does not carry .noindex")
	}
	fd, err := unix.Open(d.paths.state, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		d.t.Fatal(err)
	}
	defer func() { _ = unix.Close(fd) }()
	if err = checkBackupExclusion(fd); err != nil {
		d.t.Fatal(err)
	}
	if _, hash := d.job("system/" + d.paths.label); hash != rec.CDHash {
		d.t.Fatalf("the daemon runs %s, the install recorded %s", hash, rec.CDHash)
	}
	return rec
}

func (d *ciDaemon) requireRemoved() {
	d.t.Helper()
	for _, path := range []string{d.paths.daemonPlist, d.paths.sessionPlist, d.paths.newsyslog, d.paths.log, d.paths.log + ".0.bz2", d.paths.program, d.paths.state, d.paths.nodeDir,
		filepath.Join(d.paths.nodeDir, daemonRecordName), filepath.Join(d.paths.nodeDir, readinessName), d.paths.metadata(), filepath.Join(d.paths.nodeDir, installRecordName), filepath.Join(d.paths.nodeDir, "accounts.json")} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			d.t.Fatalf("%s: %v", path, err)
		}
	}
	d.requireNoJob("system/" + d.paths.label)
	d.requireNoJob(d.host.sessionTarget(d.person.UID))
	for _, record := range []string{"/Users/" + d.paths.account, "/Groups/" + d.paths.account} {
		if rawExists(d.t, record) {
			d.t.Fatalf("%s is still in the directory", record)
		}
	}
}

func TestPrivilegedTheDaemonIsInstalledRunsUpdatesByRenameAndIsUninstalled(t *testing.T) {
	d := newCIDaemon(t)
	if disabled, err := d.host.launchctl.disabled(systemDomain, d.paths.label); err != nil || disabled {
		t.Fatalf("print-disabled: %v %v", disabled, err)
	}
	if err := d.install(); err != nil {
		t.Fatal(err)
	}
	first := d.requireInstalled()
	if err := d.install(); !errors.Is(err, errAlreadyInstalled) {
		t.Fatalf("a second install: %v", err)
	}
	if again := d.requireInstalled(); again != first {
		t.Fatalf("a refused install changed the record: %+v", again)
	}
	stopSupervisor := d.standInSupervisor()
	ready := d.awaitReady()
	daemonPID, _ := d.job("system/" + d.paths.label)
	sessionPID, sessionHash := d.job(d.host.sessionTarget(d.person.UID))
	if sessionHash != first.CDHash || ready.CDHash != first.CDHash || int(ready.Node.PID) != sessionPID || int(ready.Daemon.PID) != daemonPID {
		t.Fatalf("the session node runs %s, the readiness record says %+v", sessionHash, ready)
	}

	d.program, d.host.version = d.two, "v1.0.1"
	if err := updateDaemonOn(d.host); err != nil {
		t.Fatal(err)
	}
	second := d.requireInstalled()
	if second.CDHash == first.CDHash || second.Updating != "" || second.Version != "v1.0.1" || second.InstallID != first.InstallID {
		t.Fatalf("record after the update %+v, before %+v", second, first)
	}
	newDaemon, daemonHash := d.job("system/" + d.paths.label)
	newSession, newSessionHash := d.job(d.host.sessionTarget(d.person.UID))
	if newDaemon == daemonPID || newSession == sessionPID || daemonHash != second.CDHash || newSessionHash != second.CDHash {
		t.Fatalf("daemon %d->%d %s, node %d->%d %s, want %s", daemonPID, newDaemon, daemonHash, sessionPID, newSession, newSessionHash, second.CDHash)
	}
	if ready, found, err := d.paths.loadReadiness(); err != nil || !found || ready.CDHash != second.CDHash || int(ready.Node.PID) != newSession || int(ready.Daemon.PID) != newDaemon {
		t.Fatalf("the update returned before the supervisor recorded the new node: %+v %v %v", ready, found, err)
	}

	d.host.version = "v0.9.0"
	if err := updateDaemonOn(d.host); !errors.Is(err, errDaemonDowngrade) {
		t.Fatalf("a downgrade: %v", err)
	}
	d.host.version = "v1.0.1"
	d.out.Reset()
	if err := updateDaemonOn(d.host); err != nil || !strings.Contains(d.out.String(), "already") {
		t.Fatalf("the same program again: %v %q", err, d.out.String())
	}
	if pid, _ := d.job("system/" + d.paths.label); pid != newDaemon {
		t.Fatal("the same program restarted the daemon")
	}

	stopSupervisor()
	if _, found, err := d.paths.loadReadiness(); err != nil || found {
		t.Fatalf("the supervisor left its readiness record when its pair ended: %v %v", found, err)
	}
	leftover := readinessRecord{CDHash: strings.Repeat("a", 40), Node: nodeIdentity{PID: 2, Start: "1.000001", Version: 1}, Daemon: nodeIdentity{PID: 3, Start: "1.000001", Version: 1}}
	if err := d.paths.saveReadiness(leftover); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.paths.log+".0.bz2", []byte("rotated"), 0600); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(d.paths.copyDir, "keep-me")
	if err := os.WriteFile(foreign, []byte("not ours"), 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := uninstallDaemonOn(d.host); !errors.Is(err, errNodeDirLeft) {
			t.Fatalf("an uninstall that leaves the node's directory must say so: %v", err)
		}
		if got, err := os.ReadFile(foreign); err != nil || string(got) != "not ours" {
			t.Fatalf("a file the records do not name: %q %v", got, err)
		}
		if _, err := os.Lstat(d.paths.nodeDir); err != nil {
			t.Fatalf("the node's directory: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(d.paths.nodeDir, readinessName)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the uninstall left the readiness record: %v", err)
		}
	}
	if err := os.Remove(foreign); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := uninstallDaemonOn(d.host); err != nil {
			t.Fatal(err)
		}
		d.requireRemoved()
	}
}

func TestPrivilegedSystemIntegrityProtectionOffRefusesTheInstallAndChangesNothing(t *testing.T) {
	d := newCIDaemon(t)
	d.host.sip = func() error { return ErrHandoffPolicy }
	if err := d.install(); !errors.Is(err, ErrHandoffPolicy) {
		t.Fatalf("got %v", err)
	}
	d.requireRemoved()
	if _, err := os.Lstat(d.paths.nodeDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused install made %s: %v", d.paths.nodeDir, err)
	}
}

func TestPrivilegedAnInstallStoppedAtAnyStepRunsAgainToTheEnd(t *testing.T) {
	for _, step := range []string{"accounts", "metadata", "commit", "state", "services", "bootstrap"} {
		t.Run(step, func(t *testing.T) {
			d := newCIDaemon(t)
			stop := errors.New("stopped at " + step)
			armed := true
			once := func() error {
				if armed {
					armed = false
					return stop
				}
				return nil
			}
			switch step {
			case "accounts":
				run := d.host.makeAccounts
				d.host.makeAccounts = func(login string) (installedAccounts, error) {
					if err := once(); err != nil {
						return installedAccounts{}, err
					}
					return run(login)
				}
			case "metadata":
				run := d.host.writeMetadata
				d.host.writeMetadata = func(a installedAccounts) error {
					if err := once(); err != nil {
						return err
					}
					return run(a)
				}
			case "commit":
				run := d.host.commit
				d.host.commit = func(s stagedProgram, owned []string) error { return errors.Join(run(s, owned), once()) }
			case "state":
				run := d.host.prepareState
				d.host.prepareState = func() error { return errors.Join(run(), once()) }
			case "services":
				run := d.host.writeServices
				d.host.writeServices = func(r daemonRecord) error { return errors.Join(run(r), once()) }
			case "bootstrap":
				run := d.host.launchctl
				d.host.launchctl = func(args ...string) (string, error) {
					if args[0] == "bootstrap" && args[1] == systemDomain {
						if err := once(); err != nil {
							return "", err
						}
					}
					return run(args...)
				}
			}
			if err := d.install(); !errors.Is(err, stop) {
				t.Fatalf("the first run: %v", err)
			}
			if rec, found, err := d.paths.loadRecord(); err != nil || !found || rec.Phase != phaseFiles {
				t.Fatalf("the record of a stopped install: %+v %v %v", rec, found, err)
			}
			d.requireNoJob("system/" + d.paths.label)
			if err := d.install(); err != nil {
				t.Fatalf("the second run: %v", err)
			}
			d.requireInstalled()
			if err := uninstallDaemonOn(d.host); err != nil {
				t.Fatal(err)
			}
			d.requireRemoved()
		})
	}
}

func TestPrivilegedAnInstallRefusesWhatNoRecordDescribesAndLeavesItAlone(t *testing.T) {
	d := newCIDaemon(t)
	if err := os.WriteFile(d.paths.daemonPlist, []byte("someone else's"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := d.install(); !errors.Is(err, errUnrecorded) {
		t.Fatalf("got %v", err)
	}
	if got, err := os.ReadFile(d.paths.daemonPlist); err != nil || string(got) != "someone else's" {
		t.Fatalf("the foreign file: %q %v", got, err)
	}
	for _, path := range []string{d.paths.nodeDir, d.paths.state, d.paths.program} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a refused install made %s: %v", path, err)
		}
	}
	if rawExists(t, "/Users/"+d.paths.account) || rawExists(t, "/Groups/"+d.paths.account) {
		t.Fatal("a refused install made the gate's account")
	}
	if err := uninstallDaemonOn(d.host); err != nil {
		t.Fatalf("an uninstall with no records: %v", err)
	}
	if _, err := os.Lstat(d.paths.daemonPlist); err != nil {
		t.Fatal("an uninstall removed a file no record names")
	}
}

func TestPrivilegedAnUpdateIsAnErrorWhenNoNodeComesUpInTheSessionAndRunsAgain(t *testing.T) {
	d := newCIDaemon(t)
	if err := d.install(); err != nil {
		t.Fatal(err)
	}
	first := d.requireInstalled()
	stopSupervisor := d.standInSupervisor()
	d.awaitReady()
	if err := os.WriteFile(d.paths.sessionPlist, []byte("not a property list"), 0644); err != nil {
		t.Fatal(err)
	}
	d.program, d.host.version = d.two, "v1.0.1"
	d.host.pairWait = daemonWait{attempts: 3, interval: time.Millisecond, sleep: func(time.Duration) {}}
	err := updateDaemonOn(d.host)
	if err == nil || !strings.Contains(err.Error(), "the update could not be verified") {
		t.Fatalf("got %v", err)
	}
	d.requireNoJob("system/" + d.paths.label)
	d.requireNoJob(d.host.sessionTarget(d.person.UID))
	requireFile(t, d.paths.sessionPlist, 0644, []byte("not a property list"))
	if err = os.WriteFile(d.paths.sessionPlist, d.paths.sessionPlistBytes(), 0644); err != nil {
		t.Fatal(err)
	}
	d.host.pairWait = daemonWait{attempts: pairWaitAttempts, interval: waitInterval, budget: pairWaitBudget, sleep: time.Sleep}
	if err = updateDaemonOn(d.host); err != nil {
		t.Fatalf("the update run again: %v", err)
	}
	second := d.requireInstalled()
	if second.CDHash == first.CDHash || second.Updating != "" {
		t.Fatalf("record %+v", second)
	}
	if _, hash := d.job(d.host.sessionTarget(d.person.UID)); hash != second.CDHash {
		t.Fatalf("the node runs %s", hash)
	}
	stopSupervisor()
	if err = uninstallDaemonOn(d.host); err != nil {
		t.Fatal(err)
	}
	d.requireRemoved()
}

func TestPrivilegedAnUninstallRefusesAServiceFileThatWasChangedAndKeepsIt(t *testing.T) {
	d := newCIDaemon(t)
	if err := d.install(); err != nil {
		t.Fatal(err)
	}
	d.requireInstalled()
	if err := os.WriteFile(d.paths.daemonPlist, []byte("changed by someone"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := uninstallDaemonOn(d.host); !errors.Is(err, errServiceChanged) {
		t.Fatalf("got %v", err)
	}
	requireFile(t, d.paths.daemonPlist, 0644, []byte("changed by someone"))
	if _, found, err := d.paths.loadRecord(); err != nil || !found {
		t.Fatal("the record of a refused uninstall is gone")
	}
	if err := os.WriteFile(d.paths.daemonPlist, d.paths.daemonPlistBytes(), 0644); err != nil {
		t.Fatal(err)
	}
	if err := uninstallDaemonOn(d.host); err != nil {
		t.Fatal(err)
	}
	d.requireRemoved()
}

func TestPrivilegedAnInstallRefusesALogOrControlDirectoryThatWasThereAndLeavesBothAlone(t *testing.T) {
	d := newCIDaemon(t)
	if err := os.WriteFile(d.paths.log, []byte("someone else's"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(d.paths.log, 0644); err != nil {
		t.Fatal(err)
	}
	if err := d.install(); !errors.Is(err, errUnrecorded) {
		t.Fatalf("a log that was there: %v", err)
	}
	if err := os.Remove(d.paths.log); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(d.paths.control, 0755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d.paths.control) })
	if err := os.WriteFile(filepath.Join(d.paths.control, "kept"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := d.install(); !errors.Is(err, errUnrecorded) {
		t.Fatalf("a control directory that was there: %v", err)
	}
	if err := uninstallDaemonOn(d.host); err != nil {
		t.Fatalf("an uninstall with no records: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(d.paths.control, "kept")); err != nil {
		t.Fatal("an uninstall removed a control directory no record names")
	}
}

func TestPrivilegedAnInstallInterruptedAfterItsFirstRecordRemovesNeitherTheLogNorTheControlDirectory(t *testing.T) {
	d := newCIDaemon(t)
	stop := errors.New("stopped at the account")
	d.host.makeAccounts = func(string) (installedAccounts, error) {
		if err := os.WriteFile(d.paths.log, []byte("made later by someone else"), 0644); err != nil {
			return installedAccounts{}, err
		}
		if err := os.Mkdir(d.paths.control, 0755); err != nil {
			return installedAccounts{}, err
		}
		return installedAccounts{}, stop
	}
	t.Cleanup(func() { _ = os.RemoveAll(d.paths.control) })
	if err := d.install(); !errors.Is(err, stop) {
		t.Fatalf("got %v", err)
	}
	if rec := d.record(); rec.Log != "" || rec.Control != "" {
		t.Fatalf("an install that made neither recorded %+v", rec)
	}
	if err := uninstallDaemonOn(d.host); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(d.paths.log); err != nil || string(got) != "made later by someone else" {
		t.Fatalf("the log: %q %v", got, err)
	}
	if _, err := os.Lstat(d.paths.control); err != nil {
		t.Fatalf("the control directory: %v", err)
	}
}

func TestPrivilegedAControlDirectoryTheDaemonMadeIsRecordedAndRemovedByTheUninstall(t *testing.T) {
	d := newCIDaemon(t)
	run := d.host.launchctl
	d.host.launchctl = func(args ...string) (string, error) {
		out, err := run(args...)
		if err == nil && args[0] == "bootstrap" && args[1] == systemDomain {
			if mkErr := os.Mkdir(d.paths.control, 0755); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
				return out, mkErr
			}
		}
		return out, err
	}
	t.Cleanup(func() { _ = os.RemoveAll(d.paths.control) })
	if err := d.install(); err != nil {
		t.Fatal(err)
	}
	if rec := d.requireInstalled(); rec.Log != madeMade || rec.Control != madeMade {
		t.Fatalf("record %+v", rec)
	}
	if err := uninstallDaemonOn(d.host); err != nil {
		t.Fatal(err)
	}
	d.requireRemoved()
	if _, err := os.Lstat(d.paths.control); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the control directory is still there: %v", err)
	}
}

func TestPrivilegedAnInstallThatStoppedRightAfterMakingAPathIsRunAgainOrUninstalledWithNothingLeft(t *testing.T) {
	for _, c := range []struct {
		name    string
		stopsAt func(daemonRecord) bool
		path    func(*ciDaemon) string
	}{
		{"log", func(r daemonRecord) bool { return r.Log == madeMade }, func(d *ciDaemon) string { return d.paths.log }},
		{"state", func(r daemonRecord) bool { return r.StateDir == madeMade }, func(d *ciDaemon) string { return d.paths.state }},
		{"metadata", func(r daemonRecord) bool { return r.Metadata == madeMade }, func(d *ciDaemon) string { return d.paths.metadata() }},
		{"control", func(r daemonRecord) bool { return r.Control == madeMade }, func(d *ciDaemon) string { return d.paths.control }},
	} {
		for _, again := range []bool{false, true} {
			name := c.name + "/uninstall"
			if again {
				name = c.name + "/install again"
			}
			t.Run(name, func(t *testing.T) {
				d := newCIDaemon(t)
				crash := errors.New("crashed after making " + c.name)
				armed := true
				save := d.host.save
				d.host.save = func(r daemonRecord) error {
					if armed && c.stopsAt(r) {
						armed = false
						return crash
					}
					return save(r)
				}
				launchctl := d.host.launchctl
				d.host.launchctl = func(args ...string) (string, error) {
					out, err := launchctl(args...)
					if err == nil && args[0] == "bootstrap" && args[1] == systemDomain {
						if mkErr := os.Mkdir(d.paths.control, 0755); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
							return out, mkErr
						}
					}
					return out, err
				}
				t.Cleanup(func() { _ = os.RemoveAll(d.paths.control) })
				if err := d.install(); !errors.Is(err, crash) {
					t.Fatalf("the first run: %v", err)
				}
				if _, err := os.Lstat(c.path(d)); err != nil {
					t.Fatalf("the install had made %s: %v", c.name, err)
				}
				if again {
					if err := d.install(); err != nil {
						t.Fatalf("the second run: %v", err)
					}
					d.requireInstalled()
				}
				if err := uninstallDaemonOn(d.host); err != nil {
					t.Fatal(err)
				}
				d.requireRemoved()
				for _, path := range []string{c.path(d), d.paths.control} {
					if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("%s is still there: %v", path, err)
					}
				}
			})
		}
	}
}

func TestPrivilegedAPathThatAppearedAfterTheFirstRecordIsRefusedByTheNextRunAndKept(t *testing.T) {
	d := newCIDaemon(t)
	stop := errors.New("stopped at the account")
	d.host.makeAccounts = func(string) (installedAccounts, error) { return installedAccounts{}, stop }
	if err := d.install(); !errors.Is(err, stop) {
		t.Fatalf("got %v", err)
	}
	if err := os.Mkdir(d.paths.state, 0700); err != nil {
		t.Fatal(err)
	}
	foreignState := filepath.Join(d.paths.state, "kept")
	if err := os.WriteFile(foreignState, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	d.host = newDaemonHost(d.paths, "v1.0.0", &d.out)
	d.host.terminal = func() bool { return true }
	d.host.sip = func() error { return nil }
	d.host.stage = func() (stagedProgram, error) {
		src, err := os.Open(d.program)
		if err != nil {
			return stagedProgram{}, err
		}
		defer func() { _ = src.Close() }()
		return d.paths.stageProgram(runCodesign, src)
	}
	if err := d.install(); !errors.Is(err, errUnrecorded) {
		t.Fatalf("a state directory no record names: %v", err)
	}
	if rec := d.record(); rec.StateDir != "" {
		t.Fatalf("the record claims it: %+v", rec)
	}
	if err := uninstallDaemonOn(d.host); !errors.Is(err, errNodeDirLeft) && err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(foreignState); err != nil || string(got) != "x" {
		t.Fatalf("the state directory no record names: %q %v", got, err)
	}
}

func TestPrivilegedAnUninstallRemovesTheStagingFilesOfACrashedInstallAndAnInstallClearsThem(t *testing.T) {
	d := newCIDaemon(t)
	stop := errors.New("stopped at the copy")
	run := d.host.commit
	armed := true
	d.host.commit = func(s stagedProgram, owned []string) error {
		if armed {
			armed = false
			return stop
		}
		return run(s, owned)
	}
	if err := d.install(); !errors.Is(err, stop) {
		t.Fatalf("got %v", err)
	}
	for _, dir := range []string{d.paths.nodeDir, filepath.Dir(d.paths.daemonPlist), filepath.Dir(d.paths.newsyslog)} {
		if err := os.WriteFile(filepath.Join(dir, installStagingPrefix+"crashed"), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_ = os.Remove(filepath.Join(filepath.Dir(d.paths.daemonPlist), installStagingPrefix+"crashed"))
		_ = os.Remove(filepath.Join(filepath.Dir(d.paths.newsyslog), installStagingPrefix+"crashed"))
	})
	if err := d.install(); err != nil {
		t.Fatalf("the second run: %v", err)
	}
	d.requireInstalled()
	for _, dir := range []string{d.paths.nodeDir, filepath.Dir(d.paths.daemonPlist), filepath.Dir(d.paths.newsyslog)} {
		if _, err := os.Lstat(filepath.Join(dir, installStagingPrefix+"crashed")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a staging file survived the install in %s: %v", dir, err)
		}
	}
	if err := os.WriteFile(filepath.Join(d.paths.nodeDir, installStagingPrefix+"again"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := uninstallDaemonOn(d.host); err != nil {
		t.Fatal(err)
	}
	d.requireRemoved()
}

func TestPrivilegedAProvisionedRootFileIsPublishedByOneNameAndACrashRightAfterLeavesOnlyThatName(t *testing.T) {
	requirePrivileged(t)
	dir, err := os.MkdirTemp("/Library", "taskto-ci-provision-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "record.json")
	data := []byte(`{"kept":true}`)
	same := func(existing []byte) error {
		if !bytes.Equal(existing, data) {
			return errors.New("differs")
		}
		return nil
	}
	crash := errors.New("crashed right after the publish")
	real := publishNoReplace
	published := 0
	publishNoReplace = func(fd int, from, to string) error {
		if err := real(fd, from, to); err != nil {
			return err
		}
		published++
		return crash
	}
	t.Cleanup(func() { publishNoReplace = real })
	if err = provisionRootFileAt(path, data, same); !errors.Is(err, crash) || published != 1 {
		t.Fatalf("got %v after %d publishes", err, published)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "record.json" {
		t.Fatalf("names after the crash: %v %v", entries, err)
	}
	var st unix.Stat_t
	if err = unix.Lstat(path, &st); err != nil || st.Nlink != 1 {
		t.Fatalf("the record: %v %d", err, st.Nlink)
	}
	publishNoReplace = real
	if err = provisionRootFileAt(path, data, same); err != nil {
		t.Fatalf("the run after the crash: %v", err)
	}
	if err = provisionRootFileAt(path, []byte("other"), same); err != nil {
		t.Fatalf("an existing record is checked, not replaced: %v", err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, data) {
		t.Fatalf("the record holds %q", got)
	}
}

func TestPrivilegedAnInstallAndAnUninstallClearTheTwoLinksOfAnInterruptedMetadataPublish(t *testing.T) {
	d := newCIDaemon(t)
	stop := errors.New("stopped at the copy")
	run := d.host.commit
	armed := true
	d.host.commit = func(s stagedProgram, owned []string) error {
		if armed {
			armed = false
			return stop
		}
		return run(s, owned)
	}
	if err := d.install(); !errors.Is(err, stop) {
		t.Fatalf("got %v", err)
	}
	linked := filepath.Join(d.paths.nodeDir, installStagingPrefix+"linked")
	if err := os.Link(d.paths.metadata(), linked); err != nil {
		t.Fatal(err)
	}
	if err := d.install(); err != nil {
		t.Fatalf("the second run: %v", err)
	}
	d.requireInstalled()
	if _, err := os.Lstat(linked); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the second name survived: %v", err)
	}
	if err := os.Link(d.paths.metadata(), linked); err != nil {
		t.Fatal(err)
	}
	if err := uninstallDaemonOn(d.host); err != nil {
		t.Fatal(err)
	}
	d.requireRemoved()
}

func TestPrivilegedAnUninstallLeavesAProgramTheRecordDoesNotHoldAndReportsIt(t *testing.T) {
	d := newCIDaemon(t)
	if err := d.install(); err != nil {
		t.Fatal(err)
	}
	d.requireInstalled()
	if err := installRootFile(d.paths.copyDir, filepath.Base(d.paths.program), programMode, strings.NewReader("somebody else's program")); err != nil {
		t.Fatal(err)
	}
	if err := uninstallDaemonOn(d.host); !errors.Is(err, errProgramChanged) {
		t.Fatalf("got %v", err)
	}
	requireFile(t, d.paths.program, 0755, []byte("somebody else's program"))
	if _, found, err := d.paths.loadRecord(); err != nil || !found {
		t.Fatal("the record of a refused uninstall is gone")
	}
}

func TestPrivilegedAnInstallRefusesAProgramOrAServiceFileThatAppearedAfterItsFirstTryAndKeepsIt(t *testing.T) {
	for _, step := range []string{"program", "services"} {
		t.Run(step, func(t *testing.T) {
			d := newCIDaemon(t)
			stop := errors.New("stopped at " + step)
			armed := true
			switch step {
			case "program":
				run := d.host.commit
				d.host.commit = func(s stagedProgram, owned []string) error {
					if armed {
						armed = false
						return stop
					}
					return run(s, owned)
				}
			case "services":
				run := d.host.writeServices
				d.host.writeServices = func(r daemonRecord) error {
					if armed {
						armed = false
						return stop
					}
					return run(r)
				}
			}
			if err := d.install(); !errors.Is(err, stop) {
				t.Fatalf("the first run: %v", err)
			}
			foreign := d.paths.program
			dir, name, mode := d.paths.copyDir, filepath.Base(foreign), uint32(programMode)
			if step == "services" {
				foreign = d.paths.daemonPlist
				dir, name, mode = filepath.Dir(foreign), filepath.Base(foreign), plistMode
			}
			if err := installRootFile(dir, name, mode, strings.NewReader("somebody else's")); err != nil {
				t.Fatal(err)
			}
			if err := d.install(); !errors.Is(err, errUnrecorded) {
				t.Fatalf("the second run: %v", err)
			}
			requireFile(t, foreign, uint16(mode), []byte("somebody else's"))
			d.requireNoJob("system/" + d.paths.label)
		})
	}
}

func TestPrivilegedAnUninstallKeepsRotatedLogsOfAnInstallThatNeverWroteTheRotationEntry(t *testing.T) {
	d := newCIDaemon(t)
	crash := errors.New("crashed after recording the log as made")
	save := d.host.save
	armed := true
	d.host.save = func(r daemonRecord) error {
		if armed && r.Log == madeMade && r.Control == madeExpected {
			armed = false
			return crash
		}
		return save(r)
	}
	if err := d.install(); !errors.Is(err, crash) {
		t.Fatalf("got %v", err)
	}
	if rec := d.record(); rec.Log != madeMade || rec.NewsyslogFile == "" {
		t.Fatalf("record %+v", rec)
	}
	if _, err := os.Lstat(d.paths.newsyslog); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the rotation entry was written: %v", err)
	}
	archive := d.paths.log + ".0.bz2"
	if err := os.WriteFile(archive, []byte("older"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(archive) })
	if err := uninstallDaemonOn(d.host); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(archive); err != nil || string(got) != "older" {
		t.Fatalf("the rotated log: %q %v", got, err)
	}
	if _, err := os.Lstat(d.paths.log); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the log the install made: %v", err)
	}
}
