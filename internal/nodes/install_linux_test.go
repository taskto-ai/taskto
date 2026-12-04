package nodes

import (
	"errors"
	"os/exec"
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
	out                  strings.Builder
}

func (r *recordingHost) installed() {
	r.accounts[installerGateAccount] = dedicatedGate()
	r.groups[installerGateAccount] = true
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
		setup:        func(login string) error { return record("setup " + login) },
		copySelf:     func() error { return record("copy") },
		writeUnit:    func() error { return record("unit") },
		remove:       func(what string) error { return record("remove " + what) },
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
		out:            &r.out,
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

func TestAnInstallOverAnExistingUnitStopsTheServiceBeforeAnythingIsReplaced(t *testing.T) {
	r := newRecordingHost()
	r.host.unitPresent = func() bool { return true }
	if err := installOn(r.host, ""); err != nil {
		t.Fatal(err)
	}
	want := []string{"lock", "systemctl disable", "useradd", "setup person", "copy", "unit", "systemctl daemon-reload", "systemctl enable", "systemctl restart", "unlock"}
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

func TestAFailedInstallStepStopsTheInstallBeforeTheServiceStartsAndAnAccountItMadeIsNotAdoptedByARerun(t *testing.T) {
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
			err = installOn(r.host, "")
			if step == "useradd" {
				if err != nil || r.calls[len(r.calls)-2] != "systemctl restart" {
					t.Fatalf("a re-run did not finish: %v %v", err, r.calls)
				}
				return
			}
			if !errors.Is(err, errGateNamesTaken) || !slices.Equal(r.calls, []string{"lock", "unlock"}) {
				t.Fatalf("a re-run used the account the first run made: %v %v", err, r.calls)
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

func TestAFailedInstallOverAnEnabledUnitLeavesTheServiceDisabled(t *testing.T) {
	r := newRecordingHost()
	r.host.unitPresent = func() bool { return true }
	r.failAt = "copy"
	if err := installOn(r.host, ""); err == nil {
		t.Fatal("a failed copy succeeded")
	}
	if want := []string{"lock", "systemctl disable", "useradd", "setup person", "copy", "unlock"}; !slices.Equal(r.calls, want) {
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
		if !errors.Is(err, errGateNamesTaken) || !slices.Equal(r.calls, []string{"lock", "unlock"}) {
			t.Errorf("%s: %v %v", name, err, r.calls)
		}
	}
}

func TestAnAccountOrGroupThatAppearsWhileTheServiceStopsIsRefusedBeforeTheAccountIsMade(t *testing.T) {
	for name, appear := range map[string]func(*recordingHost){
		"an account": func(r *recordingHost) {
			r.accounts[installerGateAccount] = installerAccount{uid: 1500, gid: 1500, home: "/home/other"}
		},
		"a group": func(r *recordingHost) { r.groups[installerGateAccount] = true },
	} {
		r := newRecordingHost()
		r.host.unitPresent = func() bool { return true }
		tool := r.host.tool
		r.host.tool = func(name string, args ...string) error {
			err := tool(name, args...)
			if name == "systemctl" && args[0] == "disable" {
				appear(r)
			}
			return err
		}
		err := installOn(r.host, "")
		if !errors.Is(err, errGateNamesTaken) || slices.Contains(r.calls, "useradd") || slices.Contains(r.calls, "setup person") {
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

func TestGateStateAlreadyOnTheComputerIsRefusedBeforeAnExistingServiceIsStopped(t *testing.T) {
	r := newRecordingHost()
	r.host.unitPresent = func() bool { return true }
	r.host.statePresent = func() bool { return true }
	err := installOn(r.host, "")
	if err == nil || !strings.Contains(err.Error(), "uninstall") || !slices.Equal(r.calls, []string{"lock", "unlock"}) {
		t.Fatalf("%v %v", err, r.calls)
	}
}

func TestGateStateThatAppearsWhileTheServiceStopsIsRefusedBeforeTheAccountIsMade(t *testing.T) {
	r := newRecordingHost()
	r.host.unitPresent = func() bool { return true }
	appeared := false
	r.host.statePresent = func() bool { return appeared }
	tool := r.host.tool
	r.host.tool = func(name string, args ...string) error {
		err := tool(name, args...)
		if name == "systemctl" && args[0] == "disable" {
			appeared = true
		}
		return err
	}
	err := installOn(r.host, "")
	if err == nil || !strings.Contains(err.Error(), "uninstall") || !slices.Equal(r.calls, []string{"lock", "systemctl disable", "unlock"}) {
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

var fullUninstall = []string{"lock", "systemctl disable", "remove unit", "systemctl daemon-reload", "remove state", "remove metadata", "remove copy", "remove control", "unlock"}

func TestUninstallRemovesTheServiceFirstAndLeavesTheAccountAndGroupAndPrintsTheCommandsToRemoveThem(t *testing.T) {
	r := newRecordingHost()
	r.host.unitPresent = func() bool { return true }
	r.installed()
	if err := uninstallOn(r.host); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.calls, fullUninstall) {
		t.Fatalf("calls %v", r.calls)
	}
	if _, ok := r.accounts[installerGateAccount]; !ok || !r.groups[installerGateAccount] {
		t.Fatal("uninstall removed the account or the group")
	}
	if got := printedCommands(r.out.String()); !slices.Equal(got, []string{"sudo userdel taskto-node", "sudo groupdel taskto-node"}) {
		t.Errorf("the commands to remove them are not printed as two lines: %q", r.out.String())
	}
	for _, line := range printedCommands(r.out.String()) {
		if out, err := exec.Command("sh", "-n", "-c", line).CombinedOutput(); err != nil {
			t.Errorf("%q is not a command a shell accepts: %v %s", line, err, out)
		}
	}
	r.everyDisableStopsToo(t)
}

func printedCommands(text string) []string {
	var commands []string
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "  ") {
			commands = append(commands, strings.TrimPrefix(line, "  "))
		}
	}
	return commands
}

type brokenOutput struct{}

func (brokenOutput) Write([]byte) (int, error) { return 0, errors.New("injected write") }

func TestAFailedWriteOfThePrintedInstructionsSaysTheRemovalsFinished(t *testing.T) {
	r := newRecordingHost()
	r.host.out = brokenOutput{}
	err := uninstallOn(r.host)
	if err == nil || !strings.Contains(err.Error(), "everything was removed") || !strings.Contains(err.Error(), "injected write") || !slices.Contains(r.calls, "remove control") {
		t.Fatalf("%v %v", err, r.calls)
	}
}

func TestAFailedUninstallStepStopsBeforeTheNextOneAndARerunFinishes(t *testing.T) {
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
			if i < 2 && slices.Contains(r.calls, "remove state") {
				t.Fatalf("the credential was removed while the service may run: %v", r.calls)
			}
			if r.out.Len() != 0 {
				t.Fatalf("the commands were printed for an uninstall that failed: %q", r.out.String())
			}
			r.calls, r.failAt = nil, ""
			if err := uninstallOn(r.host); err != nil || r.calls[len(r.calls)-2] != "remove control" {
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
		if strings.HasPrefix(call, "remove") {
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
		if call == "systemctl disable" {
			t.Fatalf("called %s with nothing to remove: %v", call, r.calls)
		}
	}
}

func TestUninstallNeverRemovesAnAccountOrAGroupWhateverTheirState(t *testing.T) {
	for name, c := range map[string]struct{ account, group bool }{
		"an account and its group": {true, true},
		"an account alone":         {true, false},
		"a group alone":            {false, true},
		"neither":                  {false, false},
	} {
		r := newRecordingHost()
		if c.account {
			r.accounts[installerGateAccount] = dedicatedGate()
		}
		r.groups[installerGateAccount] = c.group
		if err := uninstallOn(r.host); err != nil {
			t.Fatal(err)
		}
		_, account := r.accounts[installerGateAccount]
		if slices.Contains(r.calls, "userdel") || slices.Contains(r.calls, "groupdel") || account != c.account || r.groups[installerGateAccount] != c.group {
			t.Errorf("%s: %v", name, r.calls)
		}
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
