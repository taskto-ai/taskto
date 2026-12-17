//go:build linux || darwin

package nodes

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/nodes/update"
)

type releaseKit struct {
	source update.Source
	priv   ed25519.PrivateKey
	files  map[string][]byte
	hits   atomic.Int64
}

func newReleaseKit(t *testing.T, version, program string, signed bool) *releaseKit {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	target := update.Target{OS: runtime.GOOS, Arch: runtime.GOARCH}
	archive, err := update.Pack(target, []byte(program))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(archive)
	file := update.File{Name: update.ArchiveName(version, target), OS: target.OS, Arch: target.Arch, Size: int64(len(archive)), SHA256: hex.EncodeToString(sum[:])}
	manifest, _ := json.Marshal(update.Manifest{
		Version: version, Protocol: update.Protocol,
		PublishedAt: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339),
		ExpiresAt:   time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		Files:       []update.File{file},
	})
	kit := &releaseKit{priv: priv, files: map[string][]byte{
		update.ManifestName:  manifest,
		update.SignatureName: update.Sign(priv, manifest),
		update.SumsName:      update.FormatSums([]update.File{file}),
		file.Name:            archive,
	}}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kit.hits.Add(1)
		if _, ok := strings.CutPrefix(r.URL.Path, "/releases/latest/download/"); ok {
			w.Header().Set("Location", "/releases/download/"+version+"/"+r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:])
			w.WriteHeader(http.StatusFound)
			return
		}
		body, ok := kit.files[r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	kit.source = update.Source{Base: server.URL + "/releases", Client: server.Client(), Target: target, Now: time.Now}
	if signed {
		kit.source.Keys = []ed25519.PublicKey{pub}
	}
	return kit
}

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
	_ = dir.Close()
	if err := updateUserOn(context.Background(), u.host, false); err != nil {
		t.Fatal(err)
	}
	if u.installed() != "the program" {
		t.Errorf("the updater replaced the program under a running node: %q", u.installed())
	}
	request, found, err := readUpdateRequest(u.state.Root)
	if err != nil || !found || request.Version != "v1.2.4" || request.SHA256 != "" && len(request.SHA256) != 64 {
		t.Fatalf("request = %+v, %v, %v", request, found, err)
	}
	if _, err := os.Stat(u.host.programPath() + ".new"); err != nil {
		t.Errorf("the staged program is missing: %v", err)
	}
	info, err := u.state.Root.Stat(updateRequestName)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("request file = %v, %v", info, err)
	}
}

func TestTheUpdateRequestIsReadStrictly(t *testing.T) {
	state, _ := newUserHome(t)
	good := `{"version":"v1.2.4","sha256":"` + strings.Repeat("a", 64) + `"}`
	for name, tc := range map[string]struct {
		body  string
		valid bool
	}{
		"good":          {good, true},
		"unknown field": {`{"version":"v1.2.4","sha256":"` + strings.Repeat("a", 64) + `","command":"x"}`, false},
		"bad version":   {`{"version":"1.2.4","sha256":"` + strings.Repeat("a", 64) + `"}`, false},
		"short hash":    {`{"version":"v1.2.4","sha256":"abc"}`, false},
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
	reports []string
	mode    string
}

func newUpdaterFixture(t *testing.T, running, offered string, signed bool) *updaterFixture {
	t.Helper()
	u := &updaterFixture{updateFixture: newUpdateFixture(t, running, offered, signed), mode: UpdateAuto}
	u.idle.Store(true)
	u.updater = &nodeUpdater{
		state:    u.state.Root,
		program:  func() (*os.Root, error) { return u.host.openSteps(u.host.backend.programSteps(), false) },
		source:   func() (update.Source, error) { return u.kit.source, nil },
		mode:     func() string { return u.mode },
		running:  running,
		idle:     u.idle.Load,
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
	bin, err := u.updater.program()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = bin.Close() }()
	staged, err := u.kit.source.Stage(context.Background(), rel, bin)
	if err != nil {
		t.Fatal(err)
	}
	return updateRequest{Version: rel.Version, SHA256: staged.SHA256}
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

func TestTheNodeRefusesAStagedProgramThatIsNotTheOneRequested(t *testing.T) {
	u := newUpdaterFixture(t, "v1.2.3", "v1.2.4", true)
	request := u.stage(t)
	if err := os.WriteFile(u.host.programPath()+".new", []byte("tampered"), 0o700); err != nil {
		t.Fatal(err)
	}
	if u.updater.install(context.Background(), request) {
		t.Fatal("installed a program that does not match its hash")
	}
	if u.installed() != "the program" {
		t.Errorf("the program changed to %q", u.installed())
	}
	request.SHA256 = strings.Repeat("0", 64)
	if u.updater.install(context.Background(), request) {
		t.Fatal("installed with a wrong hash")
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
	host.updater = func(idle func() bool) *nodeUpdater {
		probed.Store(idle != nil)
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
