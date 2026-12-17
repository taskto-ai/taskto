//go:build linux || darwin

package nodes

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/nodes/update"
)

type updateFixture struct {
	*serviceFixture
	kit     *releaseKit
	host    userUpdateHost
	answers []string
}

func newUpdateFixture(t *testing.T, running, offered string, signed bool) *updateFixture {
	t.Helper()
	f, _ := newServiceFixture(t, func(t *testing.T, home string) serviceKit { return systemdKit(t, home, true) })
	if err := installUserOn(f.host, false); err != nil {
		t.Fatal(err)
	}
	f.out.Reset()
	u := &updateFixture{serviceFixture: f, kit: newReleaseKit(t, offered, "the new program", signed)}
	u.host = userUpdateHost{
		userServiceHost: f.host,
		running:         running,
		source:          func() (update.Source, error) { return u.kit.source, nil },
		installed:       func() (string, error) { return running, nil },
		confirm: func(question string) bool {
			u.answers = append(u.answers, question)
			return true
		},
	}
	return u
}

func (u *updateFixture) installed() string {
	body, err := os.ReadFile(u.host.programPath())
	if err != nil {
		return "<" + err.Error() + ">"
	}
	return string(body)
}

func (u *updateFixture) previous() string {
	body, err := os.ReadFile(filepath.Join(filepath.Dir(u.host.programPath()), update.PreviousName))
	if err != nil {
		return "<" + err.Error() + ">"
	}
	return string(body)
}

func TestUpdateReplacesTheProgramAtomicallyAndKeepsThePrevious(t *testing.T) {
	u := newUpdateFixture(t, "v1.2.3", "v1.2.4", true)
	if err := updateUserOn(context.Background(), u.host, false); err != nil {
		t.Fatal(err)
	}
	if u.installed() != "the new program" || u.previous() != "the program" {
		t.Errorf("installed %q, previous %q", u.installed(), u.previous())
	}
	if len(u.answers) != 0 {
		t.Errorf("a signed release asked for a confirmation: %v", u.answers)
	}
	info, err := os.Stat(u.host.programPath())
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("mode = %v, %v", info, err)
	}
	if _, err := os.Lstat(u.host.programPath() + ".new"); err == nil {
		t.Error("taskto.new was left behind")
	}
}

func TestUpdateRefusesAnythingButANewerSignedReleaseOfTheSameMajor(t *testing.T) {
	for name, tc := range map[string]struct {
		running, offered string
		code             update.Code
	}{
		"the same version": {"v1.2.3", "v1.2.3", ""},
		"an older version": {"v1.2.3", "v1.2.2", update.CodeDowngrade},
		"another major":    {"v1.2.3", "v2.0.0", update.CodeMajorChange},
		"a dev build":      {"dev", "v1.2.4", update.CodeDevBuild},
	} {
		t.Run(name, func(t *testing.T) {
			u := newUpdateFixture(t, tc.running, tc.offered, true)
			err := updateUserOn(context.Background(), u.host, false)
			if tc.code == "" && err != nil || tc.code != "" && update.CodeOf(err) != tc.code {
				t.Fatalf("err = %v, want code %q", err, tc.code)
			}
			if u.installed() != "the program" {
				t.Errorf("the program changed to %q", u.installed())
			}
		})
	}
}

func TestUpdateRefusesAWrongHashBeforeItReplacesAnything(t *testing.T) {
	u := newUpdateFixture(t, "v1.2.3", "v1.2.4", true)
	for name, body := range u.kit.files {
		if strings.HasSuffix(name, ".tar.gz") {
			u.kit.files[name] = append([]byte("x"), body...)
		}
	}
	err := updateUserOn(context.Background(), u.host, false)
	if update.CodeOf(err) != update.CodeSizeMismatch && update.CodeOf(err) != update.CodeHashMismatch {
		t.Fatalf("err = %v", err)
	}
	if u.installed() != "the program" {
		t.Errorf("the program changed to %q", u.installed())
	}
	entries, _ := os.ReadDir(filepath.Dir(u.host.programPath()))
	for _, e := range entries {
		if e.Name() != userProgramName {
			t.Errorf("%s was left behind", e.Name())
		}
	}
}

func TestUpdateNeverRunsAsRootOrBesideAProtectedInstall(t *testing.T) {
	u := newUpdateFixture(t, "v1.2.3", "v1.2.4", true)
	u.host.euid = func() int { return 0 }
	if err := updateUserOn(context.Background(), u.host, false); !errors.Is(err, errUserRoot) {
		t.Fatalf("err = %v", err)
	}
	if u.kit.hits.Load() != 0 {
		t.Error("the release was fetched as root")
	}
	u.host.euid = func() int { return 1000 }
	u.host.marker = u.home
	if err := updateUserOn(context.Background(), u.host, false); !errors.Is(err, errUserModeProtected) {
		t.Fatalf("err = %v", err)
	}
}

func TestUpdateCheckOnlyChangesNothingAndSaysWhatIsAvailable(t *testing.T) {
	u := newUpdateFixture(t, "v1.2.3", "v1.2.4", true)
	if err := updateUserOn(context.Background(), u.host, true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(u.out.String(), "v1.2.4") || u.installed() != "the program" {
		t.Errorf("out %q, installed %q", u.out.String(), u.installed())
	}
	if u.kit.hits.Load() > 4 {
		t.Errorf("--check downloaded the archive: %d requests", u.kit.hits.Load())
	}
}

func TestAnUnsignedReleaseNeedsAConfirmationInATerminal(t *testing.T) {
	u := newUpdateFixture(t, "v1.2.3", "v1.2.4", false)
	u.host.confirm = func(string) bool { return false }
	if err := updateUserOn(context.Background(), u.host, false); !errors.Is(err, errUpdateDeclined) {
		t.Fatalf("err = %v", err)
	}
	if u.installed() != "the program" || !strings.Contains(u.out.String(), "not signed") {
		t.Errorf("installed %q, out %q", u.installed(), u.out.String())
	}
	u.host.terminal = func() bool { return false }
	if err := updateUserOn(context.Background(), u.host, false); !errors.Is(err, errUpdateTerminal) {
		t.Fatalf("err = %v", err)
	}
	u.host.terminal = func() bool { return true }
	u.host.confirm = func(string) bool { return true }
	if err := updateUserOn(context.Background(), u.host, false); err != nil {
		t.Fatal(err)
	}
	if u.installed() != "the new program" {
		t.Errorf("installed %q", u.installed())
	}
}

func TestUpdateInterruptedAtEveryStepKeepsAWorkingProgramAndRetries(t *testing.T) {
	for _, step := range []string{"keep-previous", "replace", "sync"} {
		t.Run(step, func(t *testing.T) {
			u := newUpdateFixture(t, "v1.2.3", "v1.2.4", true)
			cut := errors.New("cut")
			u.host.step = func(at string) error {
				if at == step {
					return cut
				}
				return nil
			}
			if err := updateUserOn(context.Background(), u.host, false); !errors.Is(err, cut) {
				t.Fatalf("err = %v", err)
			}
			if got := u.installed(); got != "the program" && got != "the new program" {
				t.Fatalf("after the cut the program is %q", got)
			}
			u.host.step = nil
			if err := updateUserOn(context.Background(), u.host, false); err != nil && u.installed() != "the new program" {
				t.Fatalf("retry: %v", err)
			}
			if u.installed() != "the new program" {
				t.Errorf("after the retry the program is %q", u.installed())
			}
		})
	}
}

func TestUpdateAsksARunningNodeInsteadOfReplacingTheProgramItself(t *testing.T) {
	u := newUpdateFixture(t, "v1.2.3", "v1.2.4", true)
	dir, err := u.state.Root.Open(".")
	if err != nil {
		t.Fatal(err)
	}
	release, err := lockServe(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := markServeProtocol(dir); err != nil {
		t.Fatal(err)
	}
	_ = dir.Close()
	if err := updateUserOn(context.Background(), u.host, false); err != nil {
		t.Fatal(err)
	}
	if u.installed() != "the program" {
		t.Errorf("the updater replaced the program under a running node: %q", u.installed())
	}
	request, found, err := readUpdateRequest(u.state.Root)
	if err != nil || !found || request != (updateRequest{Version: "v1.2.4"}) {
		t.Fatalf("request = %+v, %v, %v", request, found, err)
	}
	if _, err := os.Stat(u.host.programPath() + ".new"); err == nil {
		t.Error("the updater staged a program for a node that will fetch its own")
	}
	info, err := u.state.Root.Stat(updateRequestName)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("request file = %v, %v", info, err)
	}
}

func TestTheUpdateRequestIsReadStrictly(t *testing.T) {
	state, _ := newUserHome(t)
	good := `{"version":"v1.2.4","consent":"` + strings.Repeat("a", 64) + `"}`
	for name, tc := range map[string]struct {
		body  string
		valid bool
	}{
		"good":          {good, true},
		"no consent":    {`{"version":"v1.2.4"}`, true},
		"unknown field": {`{"version":"v1.2.4","command":"x"}`, false},
		"old hash":      {`{"version":"v1.2.4","sha256":"` + strings.Repeat("a", 64) + `"}`, true},
		"old and new":   {`{"version":"v1.2.4","sha256":"` + strings.Repeat("a", 64) + `","consent":"` + strings.Repeat("a", 64) + `"}`, false},
		"short old":     {`{"version":"v1.2.4","sha256":"abc"}`, false},
		"bad version":   {`{"version":"1.2.4"}`, false},
		"short consent": {`{"version":"v1.2.4","consent":"abc"}`, false},
		"two values":    {good + good, false},
		"too large":     {good + strings.Repeat(" ", updateRequestMax), false},
		"not json":      {`nope`, false},
	} {
		t.Run(name, func(t *testing.T) {
			if err := state.Root.WriteFile(updateRequestName, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			_, found, err := readUpdateRequest(state.Root)
			if !found || (err == nil) != tc.valid {
				t.Fatalf("found %v, err %v, want valid %v", found, err, tc.valid)
			}
		})
	}
	if err := state.Root.Remove(updateRequestName); err != nil {
		t.Fatal(err)
	}
	if err := state.Root.Symlink("elsewhere", updateRequestName); err != nil {
		t.Fatal(err)
	}
	if _, found, err := readUpdateRequest(state.Root); !found || err == nil {
		t.Errorf("a link was read: %v, %v", found, err)
	}
}

type updaterFixture struct {
	*updateFixture
	updater *nodeUpdater
	idle    atomic.Bool
	paused  atomic.Bool
	resumed atomic.Int64
	reports []string
	mode    string
}

func newUpdaterFixture(t *testing.T, running, offered string, signed bool) *updaterFixture {
	t.Helper()
	u := &updaterFixture{updateFixture: newUpdateFixture(t, running, offered, signed), mode: UpdateAuto}
	u.idle.Store(true)
	u.updater = &nodeUpdater{
		request: func() (updateRequest, bool, error) { return readUpdateRequest(u.state.Root) },
		clear:   func() { _ = u.state.Root.Remove(updateRequestName) },
		program: func() (updateTarget, error) {
			root, err := u.host.openSteps(u.host.backend.programSteps(), false)
			if err != nil {
				return nil, err
			}
			return unixTarget{root}, nil
		},
		source:  func() (update.Source, error) { return u.kit.source, nil },
		mode:    func() string { return u.mode },
		running: running,
		quiesce: func() (func(), bool) {
			if !u.idle.Load() || !u.paused.CompareAndSwap(false, true) {
				return nil, false
			}
			return func() {
				u.resumed.Add(1)
				u.paused.Store(false)
			}, true
		},
		lock: func() (func(), error) {
			dir, err := u.state.Root.Open(".")
			if err != nil {
				return nil, err
			}
			release, err := lockNamed(dir, installLockName, errors.New("another install, update or uninstall is running"))
			if err != nil {
				_ = dir.Close()
				return nil, err
			}
			return func() {
				release()
				_ = dir.Close()
			}, nil
		},
		inCopy:   func() bool { return true },
		report:   func(message string) { u.reports = append(u.reports, message) },
		poll:     5 * time.Millisecond,
		every:    time.Hour,
		first:    time.Hour,
		idleWait: time.Second,
	}
	return u
}

func (u *updaterFixture) stage(t *testing.T) updateRequest {
	t.Helper()
	rel, err := u.kit.source.Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return updateRequest{Version: rel.Version}
}

func TestTheNodeInstallsAStagedProgramOnlyWhenNoTurnRuns(t *testing.T) {
	u := newUpdaterFixture(t, "v1.2.3", "v1.2.4", true)
	request := u.stage(t)
	u.idle.Store(false)
	done := make(chan bool, 1)
	go func() { done <- u.updater.install(context.Background(), request) }()
	select {
	case <-done:
		t.Fatal("the node installed while a turn was running")
	case <-time.After(100 * time.Millisecond):
	}
	if u.installed() != "the program" {
		t.Fatalf("the program changed to %q", u.installed())
	}
	u.idle.Store(true)
	if !<-done {
		t.Fatalf("the install did not happen: %v", u.reports)
	}
	if u.installed() != "the new program" || u.previous() != "the program" {
		t.Errorf("installed %q, previous %q", u.installed(), u.previous())
	}
}

func TestTheNodeGivesUpWaitingAfterTheLimitAndChangesNothing(t *testing.T) {
	u := newUpdaterFixture(t, "v1.2.3", "v1.2.4", true)
	request := u.stage(t)
	u.idle.Store(false)
	u.updater.idleWait = 30 * time.Millisecond
	if u.updater.install(context.Background(), request) {
		t.Fatal("installed while busy")
	}
	if u.installed() != "the program" {
		t.Errorf("the program changed to %q", u.installed())
	}
}

func TestTheNodeRefusesARequestForAVersionTheSignedManifestDoesNotOffer(t *testing.T) {
	u := newUpdaterFixture(t, "v1.2.3", "v1.2.4", true)
	for _, version := range []string{"v1.2.5", "v9.9.9"} {
		if u.updater.install(context.Background(), updateRequest{Version: version}) {
			t.Fatalf("installed %s that the manifest does not offer", version)
		}
	}
	if u.installed() != "the program" {
		t.Errorf("the program changed to %q", u.installed())
	}
}

func TestTheNodeInstallsAnUnsignedReleaseOnlyForTheConsentOfTheArchiveItWasAsked(t *testing.T) {
	u := newUpdaterFixture(t, "v1.2.3", "v1.2.4", false)
	rel, err := u.kit.source.Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for name, consent := range map[string]string{"none": "", "another archive": strings.Repeat("0", 64)} {
		if u.updater.install(context.Background(), updateRequest{Version: rel.Version, Consent: consent}) {
			t.Fatalf("installed an unsigned release with %s consent", name)
		}
	}
	if u.installed() != "the program" {
		t.Fatalf("the program changed to %q", u.installed())
	}
	if !u.updater.install(context.Background(), updateRequest{Version: rel.Version, Consent: rel.File.SHA256}) {
		t.Fatalf("a confirmed unsigned release was not installed: %v", u.reports)
	}
}

func TestTheNodeRefusesARequestThatIsNotNewer(t *testing.T) {
	for _, tc := range []struct{ running, offered string }{{"v1.2.4", "v1.2.4"}, {"v1.2.5", "v1.2.4"}, {"v1.2.3", "v2.0.0"}, {"dev", "v1.2.4"}} {
		u := newUpdaterFixture(t, tc.running, tc.offered, true)
		request := u.stage(t)
		if u.updater.install(context.Background(), request) {
			t.Errorf("%s -> %s installed", tc.running, tc.offered)
		}
		if u.installed() != "the program" {
			t.Errorf("%s -> %s changed the program", tc.running, tc.offered)
		}
	}
}

func TestTheNodeDoesNotReplaceAProgramItIsNotRunningFrom(t *testing.T) {
	u := newUpdaterFixture(t, "v1.2.3", "v1.2.4", true)
	request := u.stage(t)
	u.updater.inCopy = func() bool { return false }
	if u.updater.install(context.Background(), request) || u.installed() != "the program" {
		t.Fatal("replaced the installed program from a node that runs somewhere else")
	}
}

func TestARequestFileIsConsumedAndServed(t *testing.T) {
	u := newUpdaterFixture(t, "v1.2.3", "v1.2.4", true)
	request := u.stage(t)
	if err := writeUpdateRequest(u.state.Root, request); err != nil {
		t.Fatal(err)
	}
	if !u.updater.serveRequest(context.Background()) {
		t.Fatalf("the request was not served: %v", u.reports)
	}
	if _, found, _ := readUpdateRequest(u.state.Root); found {
		t.Error("the request file was not removed")
	}
	if u.installed() != "the new program" {
		t.Errorf("installed %q", u.installed())
	}
	if err := u.state.Root.WriteFile(updateRequestName, []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	if u.updater.serveRequest(context.Background()) {
		t.Error("a garbage request was served")
	}
	if _, found, _ := readUpdateRequest(u.state.Root); found {
		t.Error("a refused request was kept")
	}
}

func TestTheDailyCheckFollowsTheUpdatesSetting(t *testing.T) {
	for name, tc := range map[string]struct {
		mode      string
		signed    bool
		installed string
		fetched   bool
		told      bool
	}{
		"auto and signed installs":       {UpdateAuto, true, "the new program", true, false},
		"notify only says so":            {UpdateNotify, true, "the program", true, true},
		"off does nothing":               {UpdateOff, true, "the program", false, false},
		"auto and unsigned only says so": {UpdateAuto, false, "the program", true, true},
	} {
		t.Run(name, func(t *testing.T) {
			u := newUpdaterFixture(t, "v1.2.3", "v1.2.4", tc.signed)
			u.mode = tc.mode
			installed := u.updater.checkAndInstall(context.Background())
			if installed != (tc.installed == "the new program") || u.installed() != tc.installed {
				t.Errorf("installed %v, program %q", installed, u.installed())
			}
			if (u.kit.hits.Load() > 0) != tc.fetched {
				t.Errorf("requests = %d", u.kit.hits.Load())
			}
			told := false
			for _, report := range u.reports {
				told = told || strings.Contains(report, "taskto node update")
			}
			if told != tc.told {
				t.Errorf("told = %v, reports %v", told, u.reports)
			}
		})
	}
}

func TestTheDailyCheckNeverUpdatesADevBuild(t *testing.T) {
	u := newUpdaterFixture(t, "dev", "v1.2.4", true)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	u.updater.first = 10 * time.Millisecond
	if u.updater.run(ctx) {
		t.Error("a dev build updated")
	}
	if u.updater.checkAndInstall(context.Background()) || u.installed() != "the program" {
		t.Error("a dev build updated")
	}
}

func TestTheNodeSettingUpdatesIsCheckedAndDefaultsToAuto(t *testing.T) {
	state, _ := newUserHome(t)
	settings, err := LoadNodeSettings(state.Root)
	if err != nil || settings.Updates != "" {
		t.Fatalf("settings = %+v, %v", settings, err)
	}
	if err := ChangeNodeSetting(state.Root, "updates", "notify", false); err != nil {
		t.Fatal(err)
	}
	if settings, _ = LoadNodeSettings(state.Root); settings.Updates != UpdateNotify {
		t.Errorf("updates = %q", settings.Updates)
	}
	if err := ChangeNodeSetting(state.Root, "updates", "sometimes", false); err == nil {
		t.Error("an unknown value was accepted")
	}
	if err := ChangeNodeSetting(state.Root, "updates", "", true); err != nil {
		t.Fatal(err)
	}
	if settings, _ = LoadNodeSettings(state.Root); settings.Updates != "" {
		t.Errorf("updates = %q after unset", settings.Updates)
	}
	if err := state.Root.WriteFile(nodeConfigFile, []byte(`{"updates":"weekly"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readNodeConfig(state.Root); err == nil {
		t.Error("a file with an unknown updates value was accepted")
	}
}

func TestDoctorChecksTheUpdateAndNeverFailsOnANewerRelease(t *testing.T) {
	h := userDoctorHost{}
	if err := h.checkUpdate(); !errors.Is(err, errDoctorNotChecked) {
		t.Errorf("no probe: %v", err)
	}
	h.update = func() error { return nil }
	if err := h.checkUpdate(); err != nil {
		t.Errorf("a current node: %v", err)
	}
	if err := productionUpdateCheck("dev")(); !errors.Is(err, errDoctorNotChecked) {
		t.Errorf("a build with no pinned key: %v", err)
	}
}

func TestServeEndsAfterAnUpdateSoTheServiceRestartsTheNewProgram(t *testing.T) {
	u := newUpdaterFixture(t, "v1.2.3", "v1.2.4", true)
	request := u.stage(t)
	if err := writeUpdateRequest(u.state.Root, request); err != nil {
		t.Fatal(err)
	}
	writeUserRecord(t, u.state, newFakeServer(t, false).record0())
	host, _ := testUserHost(t, u.state, u.home)
	var probed atomic.Bool
	host.updater = func(quiesce func() (func(), bool)) *nodeUpdater {
		probed.Store(quiesce != nil)
		return u.updater
	}
	ended := make(chan error, 1)
	go func() { ended <- serveUserMode(t.Context(), NodeOptions{}, host) }()
	select {
	case err := <-ended:
		if err != nil {
			t.Fatalf("serve ended with %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not end after the update")
	}
	if !probed.Load() || u.installed() != "the new program" {
		t.Errorf("probed %v, installed %q", probed.Load(), u.installed())
	}
}

func TestAStaleCLIDoesNotDowngradeAStoppedNodeBelowTheInstalledProgram(t *testing.T) {
	u := newUpdateFixture(t, "v1.2.3", "v1.2.4", true)
	u.host.installed = func() (string, error) { return "v1.3.0", nil }
	if err := updateUserOn(context.Background(), u.host, false); update.CodeOf(err) != update.CodeDowngrade {
		t.Fatalf("err = %v", err)
	}
	if u.installed() != "the program" {
		t.Errorf("installed %q", u.installed())
	}
	u.host.installed = func() (string, error) { return "", errors.New("no") }
	if err := updateUserOn(context.Background(), u.host, false); err == nil || u.installed() != "the program" {
		t.Errorf("an unreadable installed version let the update go on: %v", err)
	}
}

func TestProgramVersionReadsTheInstalledProgramWithAnEmptyEnvironment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "taskto")
	script := "#!/bin/sh\nprintf 'v1.2.9 %s\\n' \"${SECRET:-}\"\n"
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SECRET", "leaked")
	got, err := programVersion(path)
	if err != nil || got != "v1.2.9" {
		t.Fatalf("programVersion = %q, %v", got, err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := programVersion(path); err == nil {
		t.Error("a failing program gave a version")
	}
}

func TestTheNodeHoldsTurnsOffAcrossTheSwapAndLetsGoWhenItFails(t *testing.T) {
	u := newUpdaterFixture(t, "v1.2.3", "v1.2.4", true)
	request := u.stage(t)
	cut := errors.New("cut")
	u.updater.step = func(at string) error {
		if at == "replace" {
			if !u.paused.Load() {
				t.Error("turns were admitted during the swap")
			}
			return cut
		}
		return nil
	}
	if u.updater.install(context.Background(), request) {
		t.Fatal("the cut swap reported success")
	}
	if u.paused.Load() || u.resumed.Load() != 1 {
		t.Errorf("paused %v, resumed %d after a failed swap", u.paused.Load(), u.resumed.Load())
	}
	u.updater.step = nil
	if !u.updater.install(context.Background(), request) || !u.paused.Load() {
		t.Errorf("a good swap must succeed and keep turns off until the restart: paused %v", u.paused.Load())
	}
}

func TestTheNodeLeavesARequestPendingWhileAnotherUpdateHoldsTheInstallLock(t *testing.T) {
	u := newUpdaterFixture(t, "v1.2.3", "v1.2.4", true)
	request := u.stage(t)
	if err := writeUpdateRequest(u.state.Root, request); err != nil {
		t.Fatal(err)
	}
	dir, err := u.state.Root.Open(".")
	if err != nil {
		t.Fatal(err)
	}
	release, err := lockNamed(dir, installLockName, errors.New("busy"))
	if err != nil {
		t.Fatal(err)
	}
	if u.updater.serveRequest(context.Background()) {
		t.Fatal("swapped under another update's lock")
	}
	if _, found, _ := readUpdateRequest(u.state.Root); !found {
		t.Fatal("the request was lost while the lock was held")
	}
	if u.paused.Load() || u.installed() != "the program" {
		t.Errorf("paused %v, installed %q", u.paused.Load(), u.installed())
	}
	release()
	_ = dir.Close()
	if !u.updater.serveRequest(context.Background()) {
		t.Fatalf("the swap did not happen once the lock was free: %v", u.reports)
	}
}

func TestAStaleStagedFileIsNeverInstalledByTheNode(t *testing.T) {
	u := newUpdaterFixture(t, "v1.2.3", "v1.2.4", true)
	request := u.stage(t)
	if err := os.WriteFile(u.host.programPath()+".new", []byte("another update's half"), 0o700); err != nil {
		t.Fatal(err)
	}
	if !u.updater.install(context.Background(), request) || u.installed() != "the new program" {
		t.Fatalf("installed %q: %v", u.installed(), u.reports)
	}
}

func TestAnOldCLIsRequestIsServedByTheNewNodeFromTheSignedRelease(t *testing.T) {
	u := newUpdaterFixture(t, "v1.2.3", "v1.2.4", true)
	old := `{"version":"v1.2.4","sha256":"` + strings.Repeat("a", 64) + `"}`
	if err := u.state.Root.WriteFile(updateRequestName, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if !u.updater.serveRequest(context.Background()) {
		t.Fatalf("the old CLI's request was not served: %v", u.reports)
	}
	if u.installed() != "the new program" {
		t.Errorf("installed %q: the node must install what the signed manifest offers, whatever hash the file carried", u.installed())
	}
}

func TestAnOldCLIsRequestNeverInstallsAnUnsignedReleaseOrANonNewerOne(t *testing.T) {
	u := newUpdaterFixture(t, "v1.2.3", "v1.2.4", false)
	if u.updater.install(context.Background(), updateRequest{Version: "v1.2.4", SHA256: strings.Repeat("a", 64)}) {
		t.Fatal("an old request installed an unsigned release without a fresh confirmation")
	}
	same := newUpdaterFixture(t, "v1.2.4", "v1.2.4", true)
	if same.updater.install(context.Background(), updateRequest{Version: "v1.2.4", SHA256: strings.Repeat("a", 64)}) {
		t.Fatal("an old request installed a release that is not newer")
	}
}

func TestANewCLIDoesNotReportSuccessToAnOldRunningNode(t *testing.T) {
	u := newUpdateFixture(t, "v1.2.3", "v1.2.4", true)
	dir, err := u.state.Root.Open(".")
	if err != nil {
		t.Fatal(err)
	}
	release, err := lockServe(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	_ = dir.Close()
	err = updateUserOn(context.Background(), u.host, false)
	if !errors.Is(err, errUpdateOldNode) {
		t.Fatalf("update beside an old node: %v", err)
	}
	if _, found, _ := readUpdateRequest(u.state.Root); found {
		t.Error("a request nobody will read was written")
	}
	if strings.Contains(u.out.String(), "Asked the running node") {
		t.Errorf("the CLI said it asked a node that cannot answer: %q", u.out.String())
	}
}
