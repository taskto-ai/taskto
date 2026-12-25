package nodes

import (
	"bytes"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"taskto.ai/taskto/internal/nodereport"
	"taskto.ai/taskto/internal/winsec"
)

func openable(p winsec.Private, dir, name string) error {
	f, err := p.Open(dir, name)
	if err == nil {
		_ = f.Close()
	}
	return err
}

type installProbe struct {
	launched []string
	said     []string
}

func testInstaller(t *testing.T) (userInstaller, *installProbe) {
	t.Helper()
	state := windowsUserState(t)
	host, _ := windowsUserHost(state)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	keeper := filepath.Join(source, userKeeperName)
	if err := os.WriteFile(keeper, body, 0o700); err != nil {
		t.Fatal(err)
	}
	path := `Software\TasktoTest\` + rand.Text()
	t.Cleanup(func() {
		_ = registry.DeleteKey(registry.CURRENT_USER, path)
		_ = registry.DeleteKey(registry.CURRENT_USER, `Software\TasktoTest`)
	})
	probe := &installProbe{}
	return userInstaller{
		userHost: host,
		keeper:   keeperHost{state: state, wait: 300 * time.Millisecond},
		entry:    runEntry{path: path, name: runValueName},
		source:   func() (string, string, error) { return exe, keeper, nil },
		launch:   func(path string) error { probe.launched = append(probe.launched, path); return nil },
		admin:    func() bool { return false },
		out:      func(line string) { probe.said = append(probe.said, line) },
	}, probe
}

func TestWindowsUserInstallCopiesBothProgramsPrivatelyWritesTheRunValueAndStartsTheKeeper(t *testing.T) {
	i, probe := testInstaller(t)
	for range 2 {
		if err := i.install(); err != nil {
			t.Fatal(err)
		}
	}
	if err := i.state.policy().CheckDir(i.binDir()); err != nil {
		t.Fatal(err)
	}
	if checked, err := i.checkProgram(); !checked || err != nil {
		t.Fatalf("the installed programs are not the person's private files: %v", err)
	}
	value, err := i.entry.get()
	want := `"` + i.launcherPath() + `" keep`
	if err != nil || value != want || value != i.value() {
		t.Fatalf("the Run value is %q (%v), want %q", value, err, want)
	}
	if len(probe.launched) != 2 || probe.launched[0] != i.launcherPath() {
		t.Fatalf("the keeper was started as %v", probe.launched)
	}
	id, err := i.state.readPointer()
	if err != nil {
		t.Fatal(err)
	}
	launcherSum, err := hashProgram(i.launcherPath(), i.state.owner)
	if err != nil || !strings.HasPrefix(launcherSum, id[pairHalf+1:]) {
		t.Fatalf("the launcher is not the keeper that was installed: %v", err)
	}
}

func TestWindowsUserRunValueNamesLocalAppDataWhenTheStateIsThere(t *testing.T) {
	root, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		t.Fatal(err)
	}
	i := userInstaller{userHost: userHost{state: &NodeState{Path: filepath.Join(root, "taskto", "node"), root: root}}}
	if got, want := i.state.launcherValue(), `"%LOCALAPPDATA%\taskto\node\bin\taskto-keeper.exe" keep`; got != want {
		t.Fatalf("the Run value is %q, want %q", got, want)
	}
	if got := productionRunEntry(); got.path != `Software\Microsoft\Windows\CurrentVersion\Run` || got.name != "taskto-node" {
		t.Fatalf("the production entry is %+v", got)
	}
}

func TestWindowsUserInstallRefusesWithoutTheKeeperBesideTheProgramAndWritesNothing(t *testing.T) {
	i, probe := testInstaller(t)
	i.source = func() (string, string, error) {
		exe, _ := os.Executable()
		return exe, filepath.Join(t.TempDir(), userKeeperName), nil
	}
	if err := i.install(); !errors.Is(err, errInstallSource) {
		t.Fatalf("install: %v", err)
	}
	if _, err := i.entry.get(); err == nil || len(probe.launched) != 0 {
		t.Fatalf("a refused install left a Run value or a keeper: %v %v", err, probe.launched)
	}
}

func TestWindowsUserInstallRefusesWhenElevatedOrBesideAProtectedInstall(t *testing.T) {
	for name, refuse := range map[string]func(*userInstaller){
		"privileges": func(i *userInstaller) { i.privileges = func() error { return errors.New("elevated") } },
		"protected":  func(i *userInstaller) { i.protected = func() error { return errUserModeProtected } },
	} {
		t.Run(name, func(t *testing.T) {
			i, probe := testInstaller(t)
			refuse(&i)
			if err := i.install(); err == nil {
				t.Fatal("install was allowed")
			}
			if _, err := i.entry.get(); err == nil || len(probe.launched) != 0 {
				t.Fatalf("a refused install left a Run value or a keeper: %v %v", err, probe.launched)
			}
			if _, err := os.Stat(i.binDir()); err == nil {
				t.Fatal("a refused install made the program folder")
			}
		})
	}
}

func TestWindowsUserInstallEntryRefusesBeforeItOpensTheState(t *testing.T) {
	refused := errors.New("refused")
	var opened, installed bool
	open := func() (*NodeState, error) { opened = true; return &NodeState{}, nil }
	install := func(*NodeState) error { installed = true; return nil }
	if err := installUserEntry(func() error { return refused }, open, install); !errors.Is(err, refused) || opened || installed {
		t.Fatalf("err %v, opened %v, installed %v", err, opened, installed)
	}
	if err := installUserEntry(func() error { return nil }, open, install); err != nil || !opened || !installed {
		t.Fatalf("err %v, opened %v, installed %v", err, opened, installed)
	}
}

func TestWindowsUserUninstallRemovesTheRunValueTheProgramsAndTheCredentialAndKeepsTheFilesUnlessForgotten(t *testing.T) {
	i, probe := testInstaller(t)
	if err := i.install(); err != nil {
		t.Fatal(err)
	}
	writeWindowsRecord(t, i.state, windowsUserRecord())
	if err := i.state.store().writeStatus(GateStatus{Tunnel: TunnelConnected, Written: clockBase}); err != nil {
		t.Fatal(err)
	}
	policy := i.state.policy()
	cli := filepath.Join(i.state.Path, "work", "key", "cli", "claude")
	for _, dir := range []string{filepath.Join(i.state.Path, "work"), filepath.Join(i.state.Path, "work", "key"), filepath.Join(i.state.Path, "work", "key", "cli"), cli} {
		if err := policy.EnsureDir(dir); err != nil {
			t.Fatal(err)
		}
	}
	if err := policy.WriteNew(cli, "credentials", []byte("sign-in")); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := i.uninstall(false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := i.entry.get(); !errors.Is(err, registry.ErrNotExist) {
		t.Fatalf("the Run value is still there: %v", err)
	}
	if left, err := os.ReadDir(i.binDir()); err != nil || len(left) != 0 {
		t.Fatalf("the program folder still holds %v (%v)", left, err)
	}
	for _, name := range []string{windowsCredentialName, windowsStatusName} {
		if err := openable(policy, i.state.Path, name); err == nil {
			t.Fatalf("a plain uninstall left %s", name)
		}
	}
	if _, got := i.state.store().load(); got != recordUnpaired {
		t.Fatalf("a plain uninstall left the pairing as %v", got)
	}
	if err := openable(policy, cli, "credentials"); err != nil {
		t.Fatalf("a plain uninstall removed the CLI sign-in: %v", err)
	}
	if err := i.uninstall(true); err != nil {
		t.Fatal(err)
	}
	left, err := os.ReadDir(i.state.Path)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range left {
		switch entry.Name() {
		case serveLockName, keeperLockName, windowsPairLockName, updateLockName:
		default:
			t.Fatalf("--forget left %s", entry.Name())
		}
	}
	if len(probe.said) == 0 {
		t.Fatal("uninstall said nothing")
	}
}

func TestWindowsUserUninstallChangesNothingWhileAKeeperOrANodeStillRuns(t *testing.T) {
	for name, hold := range map[string]struct {
		lock string
		want error
	}{
		"keeper": {keeperLockName, errKeeperStillRunning},
		"node":   {serveLockName, errNodeStillRunning},
	} {
		t.Run(name, func(t *testing.T) {
			i, _ := testInstaller(t)
			if err := i.install(); err != nil {
				t.Fatal(err)
			}
			writeWindowsRecord(t, i.state, windowsUserRecord())
			held, err := i.state.policy().Lock(i.state.Path, hold.lock)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = held.Close() }()
			if err := i.uninstall(true); !errors.Is(err, hold.want) {
				t.Fatalf("uninstall: %v", err)
			}
			if _, err := i.entry.get(); err != nil {
				t.Fatalf("a refused uninstall removed the Run value: %v", err)
			}
			if _, got := i.state.store().load(); got != recordPaired {
				t.Fatalf("a refused uninstall left the pairing as %v", got)
			}
			if id, err := i.state.readPointer(); err != nil || i.state.verifyPair(id) != nil {
				t.Fatalf("a refused uninstall removed a program: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(i.state.Path, keeperStopName)); err == nil {
				t.Fatal("a refused uninstall left the stop marker")
			}
		})
	}
}

func TestWindowsUserUninstallFailsWhenAProgramCannotBeRemoved(t *testing.T) {
	i, _ := testInstaller(t)
	if err := i.install(); err != nil {
		t.Fatal(err)
	}
	keeper, err := i.state.activePath(userKeeperName)
	if err != nil {
		t.Fatal(err)
	}
	path, err := windows.UTF16PtrFromString(keeper)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(path, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	if err := i.uninstall(false); err == nil {
		t.Fatal("uninstall reported success with a program still in place")
	}
}

func holdKeeper(t *testing.T, i userInstaller) {
	t.Helper()
	f, err := i.state.policy().Lock(i.state.Path, keeperLockName)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
}

func doctorOutput(t *testing.T, i userInstaller) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := i.doctor(&out)
	return out.String(), err
}

func TestWindowsUserDoctorSaysOkForAHealthyInstallAndNotCheckedForWhatItCannotSee(t *testing.T) {
	i, _ := testInstaller(t)
	if err := i.install(); err != nil {
		t.Fatal(err)
	}
	holdKeeper(t, i)
	out, err := doctorOutput(t, i)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, line := range []string{"ok install-kind\n", "ok not-privileged\n", "ok program\n", "ok service\n", "ok state\n", "not-checked credential\n", "not-checked tunnel\n", "not-checked server\n"} {
		if !strings.Contains(out, line) {
			t.Errorf("doctor did not say %q:\n%s", line, out)
		}
	}
	for _, code := range []string{"chrome", "desktop", "git"} {
		if !strings.Contains(out, "ok "+code+"\n") && !strings.Contains(out, "not-checked "+code+"\n") {
			t.Errorf("doctor did not say ok or not-checked for %s:\n%s", code, out)
		}
	}
	if strings.Contains(out, "warning") {
		t.Errorf("doctor warned an account that is not an administrator:\n%s", out)
	}
	writeWindowsRecord(t, i.state, windowsUserRecord())
	if out, err = doctorOutput(t, i); err != nil || !strings.Contains(out, "ok credential\n") {
		t.Fatalf("a paired computer: %v\n%s", err, out)
	}
	for _, path := range []string{i.state.Path} {
		if strings.Contains(out, path) || strings.Contains(out, windowsUserRecord().credential) {
			t.Fatalf("doctor printed a path or the credential:\n%s", out)
		}
	}
}

func TestWindowsUserDoctorFailsForEachCause(t *testing.T) {
	for name, tc := range map[string]struct {
		code   string
		breaks func(*testing.T, *userInstaller)
	}{
		"not installed": {"service", func(t *testing.T, i *userInstaller) { _ = i.entry.remove() }},
		"another value": {"service", func(t *testing.T, i *userInstaller) { _ = i.entry.set(`"C:\other.exe" keep`) }},
		"no keeper":     {"service", func(*testing.T, *userInstaller) {}},
		"elevated":      {"not-privileged", func(t *testing.T, i *userInstaller) { i.privileges = func() error { return errors.New("x") } }},
		"protected":     {"install-kind", func(t *testing.T, i *userInstaller) { i.protected = func() error { return errUserModeProtected } }},
		"program gone": {"program", func(t *testing.T, i *userInstaller) {
			program, _ := i.state.activePath(userProgramName)
			_ = i.state.policy().Remove(filepath.Dir(program), userProgramName)
		}},
		"credential bad": {"credential", func(t *testing.T, i *userInstaller) { widenCredential(t, i) }},
	} {
		t.Run(name, func(t *testing.T) {
			i, _ := testInstaller(t)
			if err := i.install(); err != nil {
				t.Fatal(err)
			}
			if name != "no keeper" {
				holdKeeper(t, i)
			}
			tc.breaks(t, &i)
			out, err := doctorOutput(t, i)
			if !errors.Is(err, errDoctorFailed) || !strings.Contains(out, "failed "+tc.code+"\n") {
				t.Fatalf("doctor: %v\n%s", err, out)
			}
		})
	}
}

func TestWindowsUserDoctorWithNoInstallSaysTheAppRunsTheNode(t *testing.T) {
	i, _ := testInstaller(t)
	out, err := doctorOutput(t, i)
	if err != nil || !strings.Contains(out, "not-checked program\n") || !strings.Contains(out, "not-checked service\n") {
		t.Fatalf("doctor: %v\n%s", err, out)
	}
	var answer bytes.Buffer
	if err := i.doctorJSON(&answer, clockBase); err != nil {
		t.Fatal(err)
	}
	report, err := nodereport.Read[nodereport.Doctor](answer.String())
	if err != nil || !report.OK || strings.Count(answer.String(), windowsAbsentNote) != 2 {
		t.Fatalf("%s %v", answer.String(), err)
	}
}

func TestWindowsUserDoctorFailsForHalfAnInstall(t *testing.T) {
	entryOnly, _ := testInstaller(t)
	if err := entryOnly.entry.set(entryOnly.value()); err != nil {
		t.Fatal(err)
	}
	holdKeeper(t, entryOnly)
	if out, err := doctorOutput(t, entryOnly); err == nil || !strings.Contains(out, "failed program\n") || !strings.Contains(out, "ok service\n") {
		t.Fatalf("only the startup entry: %v\n%s", err, out)
	}
	programOnly, _ := testInstaller(t)
	if err := programOnly.install(); err != nil {
		t.Fatal(err)
	}
	if err := programOnly.entry.remove(); err != nil {
		t.Fatal(err)
	}
	holdKeeper(t, programOnly)
	if out, err := doctorOutput(t, programOnly); err == nil || !strings.Contains(out, "ok program\n") || !strings.Contains(out, "failed service\n") {
		t.Fatalf("only the program: %v\n%s", err, out)
	}
	if err := programOnly.state.policy().Remove(programOnly.binDir(), pointerName); err != nil {
		t.Fatal(err)
	}
	if out, err := doctorOutput(t, programOnly); err == nil || !strings.Contains(out, "failed program\n") {
		t.Fatalf("a launcher with no pointer: %v\n%s", err, out)
	}
}

func TestWindowsUserDoctorAnswersInJSONWithEveryCheckOfItsText(t *testing.T) {
	i, _ := testInstaller(t)
	i.privileges = func() error { return errors.New("x") }
	writeWindowsRecord(t, i.state, windowsUserRecord())
	if err := i.state.store().writeStatus(GateStatus{Server: "https://taskto.example", Tunnel: TunnelConnected, Written: clockBase}); err != nil {
		t.Fatal(err)
	}
	text, _ := doctorOutput(t, i)
	var out bytes.Buffer
	if err := i.doctorJSON(&out, clockBase); !errors.Is(err, errDoctorFailed) {
		t.Fatal(err)
	}
	report, err := nodereport.Read[nodereport.Doctor](out.String())
	if err != nil || report.OK || report.Status.State != string(StatusCurrent) || report.Status.Tunnel != string(TunnelConnected) {
		t.Fatalf("%+v %v", report, err)
	}
	var lines strings.Builder
	for _, check := range report.Checks {
		lines.WriteString(check.Result + " " + check.Code + "\n")
	}
	if lines.String() != strings.Replace(text, adminWarningLine+"\n", "", 1) {
		t.Fatalf("the JSON says\n%s\nthe text says\n%s", lines.String(), text)
	}
	for _, private := range []string{"taskto.example", windowsUserRecord().credential, i.state.Path} {
		if strings.Contains(out.String(), private) {
			t.Fatalf("the JSON holds %q", private)
		}
	}
}

func widenCredential(t *testing.T, i *userInstaller) {
	t.Helper()
	writeWindowsRecord(t, i.state, windowsUserRecord())
	widenToEveryone(t, filepath.Join(i.state.Path, "credential"))
}

func TestWindowsUserDoctorWarnsAnAdministratorAccountAboutElevation(t *testing.T) {
	for _, admin := range []bool{true, false} {
		i, _ := testInstaller(t)
		i.admin = func() bool { return admin }
		out, _ := doctorOutput(t, i)
		if got := strings.Contains(out, adminWarningLine+"\n"); got != admin {
			t.Errorf("an administrator account = %v: the warning shows = %v\n%s", admin, got, out)
		}
	}
	if !strings.Contains(adminWarningLine, "administrator rights without asking you") {
		t.Fatal("the warning does not say what the consent text says")
	}
}

func TestWindowsUserDoctorReadsTheTunnelFromTheStatusFile(t *testing.T) {
	i, _ := testInstaller(t)
	for tunnel, want := range map[TunnelCode]string{TunnelConnected: "ok tunnel\n", TunnelRevoked: "failed tunnel\n"} {
		if err := i.state.store().writeStatus(GateStatus{Tunnel: tunnel, Written: clockBase}); err != nil {
			t.Fatal(err)
		}
		out, _ := doctorOutput(t, i)
		if !strings.Contains(out, want) {
			t.Errorf("with the tunnel %s, doctor said:\n%s", tunnel, out)
		}
	}
}
