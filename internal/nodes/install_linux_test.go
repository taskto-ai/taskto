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
	groups               map[string]uint32
	lines                []string
	mark                 uint32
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
	r := &recordingHost{groups: map[string]uint32{}, accounts: map[string]installerAccount{"person": {uid: 1000, gid: 1000, home: "/home/person", shell: "/bin/sh"}}}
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
			return record(label)
		},
		setup:     func(login string) error { return record("setup " + login) },
		copySelf:  func() error { return record("copy") },
		writeUnit: func() error { return record("unit") },
		remove: func(what string) error {
			err := record("remove " + what)
			if err == nil && what == "group marker" {
				r.mark = 0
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
		groupGID: func(name string) (uint32, bool) {
			gid, ok := r.groups[name]
			return gid, ok
		},
		readMark: func() (uint32, bool) { return r.mark, r.mark != 0 },
		writeMark: func(gid uint32) error {
			if err := record("mark group"); err != nil {
				return err
			}
			r.mark = gid
			return nil
		},
	}
	return r
}

var fullInstall = []string{"lock", "useradd", "setup person", "copy", "unit", "systemctl daemon-reload", "systemctl enable", "systemctl restart", "unlock"}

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
	return installerAccount{uid: 900, gid: 900, home: "/nonexistent", shell: "/bin/false"}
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
	r.accounts[installerGateAccount] = dedicatedGate()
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
			r.accounts[installerGateAccount] = dedicatedGate()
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
	for _, step := range []string{"useradd", "setup person", "copy", "unit"} {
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
	r.accounts[installerGateAccount] = dedicatedGate()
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

func TestAnExistingDedicatedGateAccountIsKeptAndOtherAccountsOfThatNameAreRefused(t *testing.T) {
	r := newRecordingHost()
	r.accounts[installerGateAccount] = dedicatedGate()
	if err := installOn(r.host, ""); err != nil || slices.Contains(r.calls, "useradd") {
		t.Fatalf("existing account: %v %v", err, r.calls)
	}
	for name, a := range map[string]installerAccount{
		"root":        {uid: 0, gid: 900, shell: "/bin/false"},
		"root group":  {uid: 900, gid: 0, shell: "/bin/false"},
		"a login":     {uid: 900, gid: 900, shell: "/bin/bash"},
		"no shell":    {uid: 900, gid: 900},
		"a lookalike": {uid: 900, gid: 900, shell: "/bin/false "},
		"a home":      {uid: 900, gid: 900, home: "/var/lib/other", shell: "/usr/sbin/nologin"},
	} {
		r = newRecordingHost()
		r.accounts[installerGateAccount] = a
		err := installOn(r.host, "")
		if !errors.Is(err, errGateAccountNotOurs) || slices.Contains(r.calls, "setup person") {
			t.Errorf("%s: %v %v", name, err, r.calls)
		}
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
	r.accounts[installerGateAccount] = dedicatedGate()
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
			r.accounts[installerGateAccount] = dedicatedGate()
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
	r.accounts[installerGateAccount] = dedicatedGate()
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

func TestUninstallRemovesOnlyAGroupTheInstallerMarkedAndAReRunFinishesAfterAFailedGroupRemoval(t *testing.T) {
	for name, c := range map[string]struct {
		account   bool
		group     uint32
		mark      uint32
		want      []string
		groupKept bool
	}{
		"left behind by userdel":                     {true, 900, 900, []string{"userdel", "groupdel", "remove group marker"}, false},
		"removed by userdel":                         {true, 0, 900, []string{"userdel", "remove group marker"}, false},
		"only the group is left":                     {false, 900, 900, []string{"groupdel", "remove group marker"}, false},
		"nothing of it is left":                      {false, 0, 0, []string{"remove group marker"}, false},
		"a group of the name never made":             {false, 900, 0, []string{"remove group marker"}, true},
		"a marker of another group":                  {false, 901, 900, []string{"remove group marker"}, true},
		"an account of the name, a group never made": {true, 901, 0, []string{"userdel", "remove group marker"}, true},
	} {
		r := newRecordingHost()
		if c.account {
			r.accounts[installerGateAccount] = dedicatedGate()
		}
		if c.group != 0 {
			r.groups[installerGateAccount] = c.group
		}
		r.mark = c.mark
		if err := uninstallOn(r.host); err != nil {
			t.Fatal(err)
		}
		if got := groupCalls(r); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v", name, r.calls)
		}
		if c.groupKept != (c.group != 0 && !slices.Contains(r.calls, "groupdel")) {
			t.Errorf("%s: the group was removed or kept wrongly: %v", name, r.calls)
		}
		if r.mark != 0 {
			t.Errorf("%s: the marker is still there", name)
		}
	}
}

func TestAFailedGroupRemovalKeepsTheMarkerSoAReRunFinishesIt(t *testing.T) {
	r := newRecordingHost()
	r.accounts[installerGateAccount] = dedicatedGate()
	r.groups[installerGateAccount] = 900
	r.mark = 900
	r.failAt = "groupdel"
	if err := uninstallOn(r.host); err == nil {
		t.Fatal("a failed group removal was reported as done")
	}
	if r.mark != 900 || slices.Contains(r.calls, "remove group marker") {
		t.Fatalf("the marker went before the group: %v", r.calls)
	}
	delete(r.accounts, installerGateAccount)
	r.calls, r.failAt = nil, ""
	if err := uninstallOn(r.host); err != nil || !slices.Equal(groupCalls(r), []string{"groupdel", "remove group marker"}) {
		t.Fatalf("a re-run left the group: %v %v", err, r.calls)
	}
}

func TestInstallRecordsTheGroupOfTheGateAccountBeforeItIsRelied(t *testing.T) {
	for name, c := range map[string]struct {
		group   uint32
		account bool
		want    uint32
	}{
		"the account's own group": {900, true, 900},
		"another group's number":  {901, true, 0},
		"no such group":           {0, true, 0},
		"no account":              {900, false, 0},
	} {
		r := newRecordingHost()
		if c.account {
			r.accounts[installerGateAccount] = dedicatedGate()
		}
		if c.group != 0 {
			r.groups[installerGateAccount] = c.group
		}
		if err := installOn(r.host, ""); err != nil {
			t.Fatal(err)
		}
		if r.mark != c.want {
			t.Errorf("%s: marker %d, want %d", name, r.mark, c.want)
		}
		if c.want != 0 && slices.Index(r.calls, "mark group") > slices.Index(r.calls, "setup person") {
			t.Errorf("%s: the group was marked after it was relied on: %v", name, r.calls)
		}
	}
	r := newRecordingHost()
	r.accounts[installerGateAccount] = dedicatedGate()
	r.groups[installerGateAccount] = 900
	r.failAt = "mark group"
	if err := installOn(r.host, ""); err == nil || slices.Contains(r.calls, "setup person") || slices.Contains(r.calls, "systemctl restart") {
		t.Fatalf("an install went on without its marker: %v %v", err, r.calls)
	}
}

func TestUninstallRefusesWithoutRootOrATerminalOrTheLockAndNeverRemovesAnAccountItDidNotMake(t *testing.T) {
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
	for _, a := range []installerAccount{{uid: 900, gid: 900, shell: "/bin/bash"}, {uid: 900, gid: 900, home: "/srv/other", shell: "/usr/sbin/nologin"}} {
		r = newRecordingHost()
		r.accounts[installerGateAccount] = a
		if err := uninstallOn(r.host); !errors.Is(err, errGateAccountNotOurs) || slices.Contains(r.calls, "userdel") {
			t.Fatalf("%v %v", err, r.calls)
		}
	}
}
