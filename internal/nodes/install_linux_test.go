package nodes

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

type recordingHost struct {
	calls    []string
	failAt   string
	accounts map[string]installerAccount
	host     nodeHost

	lockBusy, supervisor bool
	groups               map[string]bool
	lines                []string
	mark                 bool
	badMark              bool
}

func (r *recordingHost) installed() {
	r.accounts[installerGateAccount] = dedicatedGate()
	r.mark = true
}

func (r *recordingHost) everyDisableStopsToo(t *testing.T) {
	t.Helper()
	seen := 0
	for _, line := range r.lines {
		if strings.HasPrefix(line, "systemctl disable") {
			seen++
			if line != "systemctl disable --now "+nodeUnitName {
				t.Errorf("%q disables without stopping", line)
			}
		}
	}
	if seen == 0 {
		t.Error("the service was never disabled")
	}
}

func newRecordingHost() *recordingHost {
	r := &recordingHost{groups: map[string]bool{}, accounts: map[string]installerAccount{"person": {uid: 1000, gid: 1000, home: "/home/person"}}}
	record := func(name string) error {
		r.calls = append(r.calls, name)
		if r.failAt == name {
			return errors.New("injected " + name)
		}
		return nil
	}
	r.host = nodeHost{
		root:     func() bool { return true },
		terminal: func() bool { return true },
		getenv: func(key string) string {
			if key == "SUDO_USER" {
				return "person"
			}
			return ""
		},
		policy:   func() error { return nil },
		systemd:  func() bool { return true },
		accounts: func() (map[string]installerAccount, error) { return r.accounts, nil },
		tool: func(name string, args ...string) error {
			r.lines = append(r.lines, name+" "+strings.Join(args, " "))
			label := name
			if name == "systemctl" {
				label = name + " " + args[0]
			}
			err := record(label)
			if err == nil && name == "useradd" {
				r.accounts[installerGateAccount] = dedicatedGate()
			}
			return err
		},
		setup:     func(login string) error { return record("setup " + login) },
		copySelf:  func() error { return record("copy") },
		writeUnit: func() error { return record("unit") },
		remove: func(what string) error {
			err := record("remove " + what)
			if err == nil && what == "group marker" {
				r.mark = false
			}
			return err
		},
		unitPresent:  func() bool { return false },
		statePresent: func() bool { return false },
		kernel:       func() error { return nil },
		lock: func() (func(), error) {
			if r.lockBusy {
				return nil, errors.New("busy")
			}
			r.calls = append(r.calls, "lock")
			return func() { r.calls = append(r.calls, "unlock") }, nil
		},
		supervisorRuns: func() bool { return r.supervisor },
		groupExists:    func(name string) bool { return r.groups[name] },
		readMark: func() (bool, error) {
			if r.badMark {
				return false, errUntrustedMarker
			}
			return r.mark, nil
		},
		writeMark: func() error {
			if err := record("mark"); err != nil {
				return err
			}
			r.mark = true
			return nil
		},
	}
	return r
}

var fullInstall = []string{"lock", "mark", "useradd", "setup person", "copy", "unit", "systemctl daemon-reload", "systemctl enable", "systemctl restart", "unlock"}

func TestInstallRefusesBeforeAnythingIsChanged(t *testing.T) {
	cases := map[string]struct {
		change func(*recordingHost)
		login  string
		want   error
	}{
		"not root":            {change: func(r *recordingHost) { r.host.root = func() bool { return false } }, want: errInstallNeedsRoot},
		"no terminal":         {change: func(r *recordingHost) { r.host.terminal = func() bool { return false } }, want: errInstallNeedsTerminal},
		"policy too low":      {change: func(r *recordingHost) { r.host.policy = func() error { return ErrHandoffPolicy } }, want: ErrHandoffPolicy},
		"no systemd":          {change: func(r *recordingHost) { r.host.systemd = func() bool { return false } }, want: errInstallNeedsSystemd},
		"nobody named":        {change: func(r *recordingHost) { r.host.getenv = func(string) string { return "" } }, want: errInstallPerson},
		"root named by sudo":  {change: func(r *recordingHost) { r.host.getenv = func(string) string { return "root" } }, want: errInstallPerson},
		"root named by flag":  {login: "root", want: errInstallPerson},
		"gate account named":  {login: installerGateAccount, want: errInstallPerson},
		"a name with a slash": {login: "../person", want: errInstallPerson},
		"a login that is not in the account list": {login: "stranger", want: errInstallPerson},
		"a login of user number 0":                {login: "toor", change: func(r *recordingHost) { r.accounts["toor"] = installerAccount{uid: 0, gid: 0} }, want: errInstallPerson},
		"an old kernel":                           {change: func(r *recordingHost) { r.host.kernel = func() error { return errors.New("old") } }, want: nil},
		"another install is running":              {change: func(r *recordingHost) { r.lockBusy = true }, want: nil},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRecordingHost()
			if c.change != nil {
				c.change(r)
			}
			err := installOn(r.host, c.login)
			if err == nil || (c.want != nil && !errors.Is(err, c.want)) {
				t.Fatalf("error %v, want %v", err, c.want)
			}
			if len(r.calls) != 0 {
				t.Fatalf("changes before refusing: %v", r.calls)
			}
		})
	}
}

func dedicatedGate() installerAccount {
	return installerAccount{uid: 900, gid: 900, home: "/nonexistent"}
}

func TestInstallRunsItsStepsInOrderAndStartsTheServiceLast(t *testing.T) {
	r := newRecordingHost()
	if err := installOn(r.host, ""); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.calls, fullInstall) {
		t.Fatalf("calls %v", r.calls)
	}
}

func TestAnInstallOverARunningServiceStopsItBeforeAnythingIsReplaced(t *testing.T) {
	r := newRecordingHost()
	r.host.unitPresent = func() bool { return true }
	r.installed()
	if err := installOn(r.host, ""); err != nil {
		t.Fatal(err)
	}
	want := []string{"lock", "systemctl disable", "setup person", "copy", "unit", "systemctl daemon-reload", "systemctl enable", "systemctl restart", "unlock"}
	if !slices.Equal(r.calls, want) {
		t.Fatalf("calls %v", r.calls)
	}
}

func TestTheLoginFlagWinsOverTheLoginSudoRecorded(t *testing.T) {
	r := newRecordingHost()
	r.accounts["other"] = installerAccount{uid: 1001, gid: 1001}
	if err := installOn(r.host, "other"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.calls, "setup other") || slices.Contains(r.calls, "setup person") {
		t.Fatalf("calls %v", r.calls)
	}
}

func TestAFailedInstallStepStopsTheInstallBeforeTheServiceStartsAndARerunFinishesIt(t *testing.T) {
	steps := fullInstall[1 : len(fullInstall)-2]
	for i, step := range steps {
		t.Run(step, func(t *testing.T) {
			r := newRecordingHost()
			r.failAt = step
			err := installOn(r.host, "")
			if err == nil || !strings.Contains(err.Error(), "injected "+step) {
				t.Fatalf("error %v", err)
			}
			want := slices.Clone(fullInstall[:i+2])
			if strings.HasPrefix(step, "systemctl") {
				want = append(want, "systemctl disable")
			}
			if want = append(want, "unlock"); !slices.Equal(r.calls, want) {
				t.Fatalf("calls after the failure: %v", r.calls)
			}
			r.calls, r.failAt = nil, ""
			if err := installOn(r.host, ""); err != nil {
				t.Fatal(err)
			}
			if got := r.calls[len(r.calls)-2]; got != "systemctl restart" {
				t.Fatalf("a re-run did not finish: %v", r.calls)
			}
		})
	}
}

func TestAnUnfinishedInstallNeverStartsTheService(t *testing.T) {
	for _, step := range []string{"mark", "useradd", "setup person", "copy", "unit"} {
		r := newRecordingHost()
		r.failAt = step
		_ = installOn(r.host, "")
		if slices.Contains(r.calls, "systemctl restart") || slices.Contains(r.calls, "systemctl enable") {
			t.Errorf("%s failed but the service was enabled or started: %v", step, r.calls)
		}
	}
}

func TestAnInstallThatFailsAfterItsServiceWasEnabledLeavesTheServiceDisabled(t *testing.T) {
	r := newRecordingHost()
	r.failAt = "systemctl restart"
	if err := installOn(r.host, ""); err == nil {
		t.Fatal("a failed start succeeded")
	}
	if want := []string{"systemctl daemon-reload", "systemctl enable", "systemctl restart", "systemctl disable", "unlock"}; !slices.Equal(r.calls[len(r.calls)-len(want):], want) {
		t.Fatalf("calls %v", r.calls)
	}
	r.everyDisableStopsToo(t)
}

func TestAFailedUpgradeLeavesAnEnabledServiceDisabledUntilARerunFinishes(t *testing.T) {
	r := newRecordingHost()
	r.host.unitPresent = func() bool { return true }
	r.installed()
	r.failAt = "copy"
	if err := installOn(r.host, ""); err == nil {
		t.Fatal("a failed copy succeeded")
	}
	if want := []string{"lock", "systemctl disable", "setup person", "copy", "unlock"}; !slices.Equal(r.calls, want) {
		t.Fatalf("calls %v", r.calls)
	}
	r.everyDisableStopsToo(t)
}

func TestAnInstallRefusesWhileASupervisorStartedByHandStillRuns(t *testing.T) {
	r := newRecordingHost()
	r.supervisor = true
	if err := installOn(r.host, ""); err == nil {
		t.Fatal("installed under a running supervisor")
	}
	if want := []string{"lock", "unlock"}; !slices.Equal(r.calls, want) {
		t.Fatalf("calls %v", r.calls)
	}
}

func TestAPreexistingTaskToNodeAccountOrGroupIsRefusedAndLeftUntouched(t *testing.T) {
	for name, c := range map[string]struct {
		account installerAccount
		group   bool
	}{
		"a dedicated looking account": {account: dedicatedGate(), group: true},
		"a login account":             {account: installerAccount{uid: 900, gid: 900, home: "/home/other"}, group: true},
		"an account with no group":    {account: dedicatedGate()},
		"a group alone":               {group: true},
		"an account and its group":    {account: dedicatedGate(), group: true},
	} {
		r := newRecordingHost()
		r.host.unitPresent = func() bool { return true }
		if c.account.uid != 0 {
			r.accounts[installerGateAccount] = c.account
		}
		r.groups[installerGateAccount] = c.group
		err := installOn(r.host, "")
		if !errors.Is(err, errGateNamesTaken) || !slices.Equal(r.calls, []string{"lock", "unlock"}) || r.mark {
			t.Errorf("%s: %v %v %v", name, err, r.calls, r.mark)
		}
	}
}

func TestAnInstallWithAMarkerThatIsNotTrustedChangesNothing(t *testing.T) {
	r := newRecordingHost()
	r.host.unitPresent = func() bool { return true }
	r.badMark = true
	if err := installOn(r.host, ""); !errors.Is(err, errUntrustedMarker) || !slices.Equal(r.calls, []string{"lock", "unlock"}) {
		t.Fatalf("%v %v", err, r.calls)
	}
}

func TestAnInstallThatFailedToWriteItsMarkerCreatedNothingAndAReRunFinishes(t *testing.T) {
	r := newRecordingHost()
	r.failAt = "mark"
	if err := installOn(r.host, ""); err == nil || slices.Contains(r.calls, "useradd") || len(r.accounts) != 1 || r.groups[installerGateAccount] || r.mark {
		t.Fatalf("%v %v", err, r.calls)
	}
	r.calls, r.failAt = nil, ""
	if err := installOn(r.host, ""); err != nil || !slices.Equal(r.calls, fullInstall) {
		t.Fatalf("%v %v", err, r.calls)
	}
}

func TestTheMarkerIsWrittenBeforeTheAccountIsMade(t *testing.T) {
	r := newRecordingHost()
	if err := installOn(r.host, ""); err != nil {
		t.Fatal(err)
	}
	if slices.Index(r.calls, "mark") < 0 || slices.Index(r.calls, "mark") > slices.Index(r.calls, "useradd") {
		t.Fatalf("the account was made before its marker: %v", r.calls)
	}
}

func TestAnInstallThatMadeItsAccountButStoppedFinishesWithoutAskingForANewOne(t *testing.T) {
	r := newRecordingHost()
	r.failAt = "setup person"
	_ = installOn(r.host, "")
	r.calls, r.failAt = nil, ""
	if err := installOn(r.host, ""); err != nil || slices.Contains(r.calls, "useradd") || slices.Contains(r.calls, "mark") {
		t.Fatalf("%v %v", err, r.calls)
	}
}

func TestAnOldGateStateBlocksANewGateAccountAndNothingIsCreated(t *testing.T) {
	r := newRecordingHost()
	r.host.statePresent = func() bool { return true }
	if err := installOn(r.host, ""); err == nil || slices.Contains(r.calls, "useradd") {
		t.Fatalf("%v %v", err, r.calls)
	}
}

func TestTheInstallLockIsHeldForTheWholeInstallAndReleasedAfterAFailure(t *testing.T) {
	r := newRecordingHost()
	r.failAt = "copy"
	_ = installOn(r.host, "")
	if r.calls[0] != "lock" || r.calls[len(r.calls)-1] != "unlock" {
		t.Fatalf("calls %v", r.calls)
	}
}

func TestTheUnitConfinesNothingPerUnitSoTheNodeKeepsThePersonsHome(t *testing.T) {
	for _, directive := range []string{"ProtectHome", "ProtectSystem", "PrivateMounts", "PrivateTmp", "InaccessiblePaths", "ReadOnlyPaths", "ReadWritePaths", "TemporaryFileSystem", "BindPaths", "RootDirectory", "User=", "Group="} {
		if strings.Contains(nodeUnit, directive) {
			t.Errorf("the unit sets %s", directive)
		}
	}
	allowed := []string{"Description", "After", "Wants", "Type", "WorkingDirectory", "ExecStart", "Restart", "RestartSec", "KillMode", "TimeoutStopSec", "WantedBy"}
	for _, line := range strings.Split(nodeUnit, "\n") {
		key, _, isSetting := strings.Cut(line, "=")
		if isSetting && !slices.Contains(allowed, key) {
			t.Errorf("the unit sets %s, which is not on the list of settings that leave the node its view of the computer", key)
		}
	}
	if !strings.Contains(nodeUnit, "\nExecStart="+nodeExecutable+" node supervise\n") || !strings.Contains(nodeUnit, "\nWorkingDirectory=/\n") {
		t.Fatalf("the unit does not run the root-owned copy from the root directory: %s", nodeUnit)
	}
}

var fullUninstall = []string{"lock", "systemctl disable", "remove unit", "systemctl daemon-reload", "remove state", "remove metadata", "remove copy", "remove control", "userdel", "remove group marker", "unlock"}

func TestUninstallRemovesTheServiceFirstAndTheAccountLast(t *testing.T) {
	r := newRecordingHost()
	r.host.unitPresent = func() bool { return true }
	r.installed()
	if err := uninstallOn(r.host); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.calls, fullUninstall) {
		t.Fatalf("calls %v", r.calls)
	}
	r.everyDisableStopsToo(t)
}

func TestAFailedUninstallStepStopsBeforeTheNextOneAndNeverRemovesTheAccountEarly(t *testing.T) {
	order := []string{"systemctl disable", "remove unit", "remove state", "remove metadata", "remove copy", "remove control"}
	for i, step := range order {
		t.Run(step, func(t *testing.T) {
			r := newRecordingHost()
			r.host.unitPresent = func() bool { return true }
			r.installed()
			r.failAt = step
			if err := uninstallOn(r.host); err == nil || !strings.Contains(err.Error(), "injected "+step) {
				t.Fatalf("error %v", err)
			}
			if slices.Contains(r.calls, "userdel") {
				t.Fatalf("the account was removed while %s had failed: %v", step, r.calls)
			}
			if i < 2 && slices.Contains(r.calls, "remove state") {
				t.Fatalf("the credential was removed while the service may run: %v", r.calls)
			}
			r.calls, r.failAt = nil, ""
			if err := uninstallOn(r.host); err != nil || r.calls[len(r.calls)-3] != "userdel" {
				t.Fatalf("a re-run did not finish: %v %v", err, r.calls)
			}
		})
	}
}

func TestUninstallKeepsEverythingWhileASupervisorStillRuns(t *testing.T) {
	r := newRecordingHost()
	r.host.unitPresent = func() bool { return true }
	r.installed()
	r.supervisor = true
	if err := uninstallOn(r.host); err == nil {
		t.Fatal("uninstalled under a running supervisor")
	}
	for _, call := range r.calls {
		if strings.HasPrefix(call, "remove") || call == "userdel" {
			t.Fatalf("%s ran under a running supervisor: %v", call, r.calls)
		}
	}
}

func TestUninstallOfAnUninstalledComputerChangesNothingItCannotChange(t *testing.T) {
	r := newRecordingHost()
	if err := uninstallOn(r.host); err != nil {
		t.Fatal(err)
	}
	for _, call := range r.calls {
		if call == "systemctl disable" || call == "userdel" {
			t.Fatalf("called %s with nothing to remove: %v", call, r.calls)
		}
	}
}

func groupCalls(r *recordingHost) []string {
	var got []string
	for _, call := range r.calls {
		if call == "userdel" || call == "groupdel" || call == "remove group marker" {
			got = append(got, call)
		}
	}
	return got
}

func TestUninstallRemovesOnlyWhatTheInstallerMadeAndAReRunFinishesAfterAFailedGroupRemoval(t *testing.T) {
	for name, c := range map[string]struct {
		account, group, mark bool
		want                 []string
	}{
		"left behind by userdel":            {true, true, true, []string{"userdel", "groupdel", "remove group marker"}},
		"removed by userdel":                {true, false, true, []string{"userdel", "remove group marker"}},
		"only the group is left":            {false, true, true, []string{"groupdel", "remove group marker"}},
		"nothing of it is left":             {false, false, true, []string{"remove group marker"}},
		"an account and group never made":   {true, true, false, nil},
		"a group never made":                {false, true, false, nil},
		"an account of the name never made": {true, false, false, nil},
	} {
		r := newRecordingHost()
		if c.account {
			r.accounts[installerGateAccount] = dedicatedGate()
		}
		r.groups[installerGateAccount] = c.group
		r.mark = c.mark
		if err := uninstallOn(r.host); err != nil {
			t.Fatal(err)
		}
		if got := groupCalls(r); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v", name, r.calls)
		}
		if c.mark && r.mark {
			t.Errorf("%s: the marker is still there", name)
		}
	}
}

func TestUninstallWithAMarkerThatIsNotTrustedRemovesNoAccountAndNoGroup(t *testing.T) {
	r := newRecordingHost()
	r.accounts[installerGateAccount] = dedicatedGate()
	r.groups[installerGateAccount] = true
	r.badMark = true
	if err := uninstallOn(r.host); !errors.Is(err, errUntrustedMarker) || len(groupCalls(r)) != 0 {
		t.Fatalf("%v %v", err, r.calls)
	}
}

func TestAFailedGroupRemovalKeepsTheMarkerSoAReRunFinishesIt(t *testing.T) {
	r := newRecordingHost()
	r.installed()
	r.groups[installerGateAccount] = true
	r.failAt = "groupdel"
	if err := uninstallOn(r.host); err == nil {
		t.Fatal("a failed group removal was reported as done")
	}
	if !r.mark || slices.Contains(r.calls, "remove group marker") {
		t.Fatalf("the marker went before the group: %v", r.calls)
	}
	delete(r.accounts, installerGateAccount)
	r.calls, r.failAt = nil, ""
	if err := uninstallOn(r.host); err != nil || !slices.Equal(groupCalls(r), []string{"groupdel", "remove group marker"}) {
		t.Fatalf("a re-run left the group: %v %v", err, r.calls)
	}
}

func TestUninstallRefusesWithoutRootOrATerminalOrTheLock(t *testing.T) {
	r := newRecordingHost()
	r.host.root = func() bool { return false }
	if err := uninstallOn(r.host); !errors.Is(err, errInstallNeedsRoot) || len(r.calls) != 0 {
		t.Fatalf("%v %v", err, r.calls)
	}
	r = newRecordingHost()
	r.host.terminal = func() bool { return false }
	if err := uninstallOn(r.host); !errors.Is(err, errInstallNeedsTerminal) || len(r.calls) != 0 {
		t.Fatalf("%v %v", err, r.calls)
	}
	r = newRecordingHost()
	r.lockBusy = true
	if err := uninstallOn(r.host); err == nil || len(r.calls) != 0 {
		t.Fatalf("%v %v", err, r.calls)
	}
}
