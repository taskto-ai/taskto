package nodes

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/nodes/update"
)

const (
	oldProgram = "the program"
	oldKeeper  = "the keeper"
	newProgram = "the new program"
)

type windowsUpdateFixture struct {
	t       *testing.T
	state   *NodeState
	kit     *releaseKit
	host    userUpdateHost
	out     bytes.Buffer
	asked   []string
	sourced atomic.Int64
}

func newWindowsUpdateFixture(t *testing.T, running, offered string, signed bool) *windowsUpdateFixture {
	t.Helper()
	state := windowsUserState(t)
	policy := state.policy()
	if err := policy.EnsureDir(state.binDir()); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{userProgramName: oldProgram, userKeeperName: oldKeeper} {
		if err := policy.WriteNew(state.binDir(), name, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	host, _ := windowsUserHost(state)
	f := &windowsUpdateFixture{t: t, state: state, kit: newReleaseKit(t, offered, newProgram, signed)}
	f.host = userUpdateHost{
		userHost: host,
		running:  running,
		out:      &f.out,
		source: func() (update.Source, error) {
			f.sourced.Add(1)
			return f.kit.source, nil
		},
		terminal:  func() bool { return true },
		installed: func() (string, error) { return running, nil },
		confirm: func(question string) bool {
			f.asked = append(f.asked, question)
			return true
		},
	}
	return f
}

func (f *windowsUpdateFixture) read(name string) string {
	body, err := os.ReadFile(filepath.Join(f.state.binDir(), name))
	if err != nil {
		return "<" + err.Error() + ">"
	}
	return string(body)
}

func (f *windowsUpdateFixture) unchanged() {
	f.t.Helper()
	if got := f.read(userProgramName); got != oldProgram {
		f.t.Errorf("the program changed to %q", got)
	}
	if got := f.read(userKeeperName); got != oldKeeper {
		f.t.Errorf("the keeper changed to %q", got)
	}
}

func (f *windowsUpdateFixture) leftovers() []string {
	entries, err := os.ReadDir(f.state.binDir())
	if err != nil {
		f.t.Fatal(err)
	}
	var extra []string
	for _, e := range entries {
		if e.Name() != userProgramName && e.Name() != userKeeperName {
			extra = append(extra, e.Name())
		}
	}
	return extra
}

func (f *windowsUpdateFixture) keeperHost() keeperHost {
	return keeperHost{state: f.state, program: func() (string, error) { return filepath.Join(f.state.binDir(), userProgramName), nil }}
}

func TestWindowsUserUpdateReplacesBothProgramsAndKeepsTheOldOnesBesideThem(t *testing.T) {
	f := newWindowsUpdateFixture(t, "v1.2.3", "v1.2.4", true)
	if err := updateUserOn(context.Background(), f.host, false); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		userProgramName:                         newProgram,
		userKeeperName:                          newProgram,
		userProgramName + update.WindowsOldSufx: oldProgram,
		userKeeperName + update.WindowsOldSufx:  oldKeeper,
	} {
		if got := f.read(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if extra := f.leftovers(); len(extra) != 2 {
		t.Errorf("the folder holds %v", extra)
	}
	if err := f.state.policy().CheckDir(f.state.binDir()); err != nil {
		t.Errorf("the program folder is no longer private: %v", err)
	}
}

func TestWindowsUserUpdateRefusesWhileElevatedOrBesideAProtectedInstallAndTouchesNothing(t *testing.T) {
	elevated := errors.New("elevated")
	for name, set := range map[string]func(*userHost) error{
		"elevated": func(h *userHost) error {
			h.privileges = func() error { return elevated }
			return elevated
		},
		"protected": func(h *userHost) error {
			h.protected = func() error { return errUserModeProtected }
			return errUserModeProtected
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newWindowsUpdateFixture(t, "v1.2.3", "v1.2.4", true)
			want := set(&f.host.userHost)
			for _, checkOnly := range []bool{false, true} {
				if err := updateUserOn(context.Background(), f.host, checkOnly); !errors.Is(err, want) {
					t.Fatalf("update (check only %v): %v", checkOnly, err)
				}
			}
			if f.sourced.Load() != 0 || f.kit.hits.Load() != 0 {
				t.Errorf("a refused update reached the release source %d times, %d requests", f.sourced.Load(), f.kit.hits.Load())
			}
			f.unchanged()
			if extra := f.leftovers(); len(extra) != 0 {
				t.Errorf("a refused update left %v", extra)
			}
		})
	}
}

func TestWindowsUserRealUpdateRefusesTheElevatedRunner(t *testing.T) {
	host := productionUserHost(&NodeState{})
	if host.privileges() == nil {
		t.Skip("the test process is not elevated")
	}
	f := newWindowsUpdateFixture(t, "v1.2.3", "v1.2.4", true)
	f.host.userHost.privileges = host.privileges
	if err := updateUserOn(context.Background(), f.host, false); err == nil {
		t.Fatal("an elevated update was allowed")
	}
	f.unchanged()
}

func TestWindowsUserUpdateRefusesAManifestWithABadSignatureOrAnUnpinnedKey(t *testing.T) {
	for name, spoil := range map[string]func(*windowsUpdateFixture){
		"a changed signature": func(f *windowsUpdateFixture) {
			sig := append([]byte(nil), f.kit.files[update.SignatureName]...)
			sig[len(sig)/2] ^= 0xff
			f.kit.files[update.SignatureName] = sig
		},
		"a changed manifest": func(f *windowsUpdateFixture) {
			f.kit.files[update.ManifestName] = append([]byte(" "), f.kit.files[update.ManifestName]...)
		},
		"another key": func(f *windowsUpdateFixture) {
			pub, _, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				f.t.Fatal(err)
			}
			f.kit.source.Keys = []ed25519.PublicKey{pub}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newWindowsUpdateFixture(t, "v1.2.3", "v1.2.4", true)
			spoil(f)
			err := updateUserOn(context.Background(), f.host, false)
			if code := update.CodeOf(err); code != update.CodeSignatureInvalid && code != update.CodeManifestInvalid {
				t.Fatalf("err = %v", err)
			}
			f.unchanged()
			if extra := f.leftovers(); len(extra) != 0 {
				t.Errorf("a refused update left %v", extra)
			}
			if len(f.asked) != 0 {
				t.Error("a bad signature was offered as an unsigned release")
			}
		})
	}
}

func TestWindowsUserUpdateRefusesADowngradeAnotherMajorAndADevBuild(t *testing.T) {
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
			f := newWindowsUpdateFixture(t, tc.running, tc.offered, true)
			err := updateUserOn(context.Background(), f.host, false)
			if tc.code == "" && err != nil || tc.code != "" && update.CodeOf(err) != tc.code {
				t.Fatalf("err = %v, want code %q", err, tc.code)
			}
			f.unchanged()
		})
	}
}

func TestWindowsUserUpdateRefusesAnInstalledProgramThatIsAlreadyNewer(t *testing.T) {
	f := newWindowsUpdateFixture(t, "v1.2.3", "v1.2.4", true)
	f.host.installed = func() (string, error) { return "v1.2.4", nil }
	if err := updateUserOn(context.Background(), f.host, false); err != nil {
		t.Fatal(err)
	}
	f.unchanged()
	if extra := f.leftovers(); len(extra) != 0 {
		t.Errorf("an update that did nothing left %v", extra)
	}
}

func TestWindowsUserUpdateRefusesAWrongArchiveBeforeItReplacesAnything(t *testing.T) {
	f := newWindowsUpdateFixture(t, "v1.2.3", "v1.2.4", true)
	for name, body := range f.kit.files {
		if strings.HasSuffix(name, ".zip") {
			f.kit.files[name] = append([]byte("x"), body...)
		}
	}
	err := updateUserOn(context.Background(), f.host, false)
	if code := update.CodeOf(err); code != update.CodeSizeMismatch && code != update.CodeHashMismatch {
		t.Fatalf("err = %v", err)
	}
	f.unchanged()
	if extra := f.leftovers(); len(extra) != 0 {
		t.Errorf("%v were left behind", extra)
	}
}

func TestWindowsUserUnsignedReleaseNeedsAConfirmationInATerminal(t *testing.T) {
	f := newWindowsUpdateFixture(t, "v1.2.3", "v1.2.4", false)
	f.host.terminal = func() bool { return false }
	if err := updateUserOn(context.Background(), f.host, false); !errors.Is(err, errUpdateTerminal) {
		t.Fatalf("without a terminal: %v", err)
	}
	f.unchanged()
	f.host.terminal = func() bool { return true }
	f.host.confirm = func(string) bool { return false }
	if err := updateUserOn(context.Background(), f.host, false); !errors.Is(err, errUpdateDeclined) {
		t.Fatalf("declined: %v", err)
	}
	f.unchanged()
	f.host.confirm = func(string) bool { return true }
	if err := updateUserOn(context.Background(), f.host, false); err != nil {
		t.Fatal(err)
	}
	if got := f.read(userProgramName); got != newProgram {
		t.Errorf("the confirmed update left %q", got)
	}
}

func TestWindowsUserUpdateCheckOnlyChangesNothing(t *testing.T) {
	f := newWindowsUpdateFixture(t, "v1.2.3", "v1.2.4", true)
	if err := updateUserOn(context.Background(), f.host, true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "v1.2.4") {
		t.Errorf("the check said %q", f.out.String())
	}
	f.unchanged()
	if extra := f.leftovers(); len(extra) != 0 {
		t.Errorf("a check left %v", extra)
	}
}

func TestWindowsUserUpdateNeedsAnInstalledProgram(t *testing.T) {
	f := newWindowsUpdateFixture(t, "v1.2.3", "v1.2.4", true)
	for _, name := range []string{userProgramName, userKeeperName} {
		if err := f.state.policy().Remove(f.state.binDir(), name); err != nil {
			t.Fatal(err)
		}
	}
	if err := updateUserOn(context.Background(), f.host, false); !errors.Is(err, errUpdateNoProgram) {
		t.Fatalf("update: %v", err)
	}
}

func TestWindowsUserUpdateInterruptedAtEveryStepKeepsWorkingProgramsAfterTheKeeperRepairsAndRetries(t *testing.T) {
	for _, step := range []string{"retire-current", "promote", "sync"} {
		for _, pair := range []int{1, 2} {
			t.Run(fmt.Sprintf("%s-%d", step, pair), func(t *testing.T) {
				f := newWindowsUpdateFixture(t, "v1.2.3", "v1.2.4", true)
				cut := errors.New("cut here")
				hits := 0
				f.host.step = func(at string) error {
					if at != step {
						return nil
					}
					hits++
					if hits == pair || step == "sync" {
						return cut
					}
					return nil
				}
				if err := updateUserOn(context.Background(), f.host, false); !errors.Is(err, cut) {
					t.Fatalf("err = %v", err)
				}
				f.keeperHost().maintainPrograms(false)
				for _, name := range []string{userProgramName, userKeeperName} {
					if got := f.read(name); got != oldProgram && got != oldKeeper && got != newProgram {
						t.Fatalf("after the cut %s is %q", name, got)
					}
				}
				f.host.step = nil
				if err := updateUserOn(context.Background(), f.host, false); err != nil {
					t.Fatalf("retry: %v", err)
				}
				for _, name := range []string{userProgramName, userKeeperName} {
					if got := f.read(name); got != newProgram {
						t.Errorf("after the retry %s is %q", name, got)
					}
				}
			})
		}
	}
}

func TestWindowsUserUpdateRollsBackTheFirstProgramWhenTheSecondCannotBeReplaced(t *testing.T) {
	f := newWindowsUpdateFixture(t, "v1.2.3", "v1.2.4", true)
	block := filepath.Join(f.state.binDir(), userKeeperName+update.WindowsOldSufx)
	if err := os.Mkdir(block, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(block, "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := updateUserOn(context.Background(), f.host, false); err == nil {
		t.Fatal("a swap that could not finish reported success")
	}
	f.unchanged()
	if got := f.read(userProgramName + update.WindowsOldSufx); strings.HasPrefix(got, "<") == false {
		t.Errorf("the program's .old is left as %q", got)
	}
}

func TestWindowsUserUpdateSwapRefusesAStagedProgramThatIsNotTheCheckedOne(t *testing.T) {
	f := newWindowsUpdateFixture(t, "v1.2.3", "v1.2.4", true)
	f.host.step = func(at string) error {
		if at == "promote" {
			return os.WriteFile(filepath.Join(f.state.binDir(), updateStagedName), []byte("tampered"), 0o700)
		}
		return nil
	}
	err := updateUserOn(context.Background(), f.host, false)
	if update.CodeOf(err) != update.CodeHashMismatch {
		t.Fatalf("err = %v", err)
	}
	if got := f.read(userProgramName); got != oldProgram && got != newProgram {
		t.Errorf("the program is %q", got)
	}
	if f.read(userProgramName) == "tampered" || f.read(userKeeperName) == "tampered" {
		t.Fatal("a tampered program was installed")
	}
}

func TestWindowsUserUpdateAsksARunningNodeInsteadOfReplacingTheProgramsItself(t *testing.T) {
	f := newWindowsUpdateFixture(t, "v1.2.3", "v1.2.4", true)
	release, err := f.host.lockServe()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := updateUserOn(context.Background(), f.host, false); err != nil {
		t.Fatal(err)
	}
	f.unchanged()
	request, found, err := readUpdateRequest(f.state)
	if err != nil || !found || request.Version != "v1.2.4" || !request.valid() {
		t.Fatalf("the request is %+v found %v err %v", request, found, err)
	}
	if got := f.read(updateStagedName); got != newProgram {
		t.Errorf("the staged program is %q", got)
	}
	if got := f.read(updateKeeperStagedName); got != newProgram {
		t.Errorf("the staged keeper is %q", got)
	}
}

func TestWindowsUserUpdateRequestIsReadStrictly(t *testing.T) {
	state := windowsUserState(t)
	policy := state.policy()
	if _, found, err := readUpdateRequest(state); found || err != nil {
		t.Fatalf("no request: found %v err %v", found, err)
	}
	good := updateRequest{Version: "v1.2.4", SHA256: strings.Repeat("a", 64), Keeper: strings.Repeat("b", 64)}
	if err := writeUpdateRequest(state, good); err != nil {
		t.Fatal(err)
	}
	got, found, err := readUpdateRequest(state)
	if err != nil || !found || got != good {
		t.Fatalf("read %+v found %v err %v", got, found, err)
	}
	for name, body := range map[string]string{
		"garbage":       "garbage",
		"an unknown":    `{"version":"v1.2.4","sha256":"` + good.SHA256 + `","keeper":"` + good.Keeper + `","extra":1}`,
		"no keeper":     `{"version":"v1.2.4","sha256":"` + good.SHA256 + `"}`,
		"a bad version": `{"version":"latest","sha256":"` + good.SHA256 + `","keeper":"` + good.Keeper + `"}`,
		"a bad hash":    `{"version":"v1.2.4","sha256":"zz","keeper":"` + good.Keeper + `"}`,
		"two objects":   `{"version":"v1.2.4","sha256":"` + good.SHA256 + `","keeper":"` + good.Keeper + `"}{}`,
		"too large":     strings.Repeat(" ", updateRequestMax+1),
	} {
		if err := policy.Replace(state.Path, updateRequestName, []byte(body)); err != nil {
			t.Fatal(err)
		}
		if _, found, err := readUpdateRequest(state); !found || err == nil {
			t.Errorf("%s: found %v err %v", name, found, err)
		}
	}
	if err := policy.Replace(state.Path, updateRequestName, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	widenToEveryone(t, filepath.Join(state.Path, updateRequestName))
	if _, found, err := readUpdateRequest(state); !found || err == nil {
		t.Errorf("a request anyone could write was accepted: found %v err %v", found, err)
	}
}

type windowsUpdaterFixture struct {
	*windowsUpdateFixture
	updater *nodeUpdater
	idle    atomic.Bool
	paused  atomic.Bool
	resumed atomic.Int64
	reports []string
	mode    string
	inCopy  bool
}

func newWindowsUpdaterFixture(t *testing.T, running, offered string, signed bool) *windowsUpdaterFixture {
	t.Helper()
	u := &windowsUpdaterFixture{windowsUpdateFixture: newWindowsUpdateFixture(t, running, offered, signed), mode: UpdateAuto, inCopy: true}
	u.idle.Store(true)
	u.updater = &nodeUpdater{
		request: func() (updateRequest, bool, error) { return readUpdateRequest(u.state) },
		clear:   func() { _ = u.state.policy().Remove(u.state.Path, updateRequestName) },
		program: u.state.openBin,
		source:  func() (update.Source, error) { return u.kit.source, nil },
		mode:    func() string { return u.mode },
		running: running,
		quiesce: func() (func(), bool) {
			if !u.idle.Load() || !u.paused.CompareAndSwap(false, true) {
				return nil, false
			}
			return func() {
				u.paused.Store(false)
				u.resumed.Add(1)
			}, true
		},
		lock:     u.state.lockUpdate,
		inCopy:   func() bool { return u.inCopy },
		report:   func(line string) { u.reports = append(u.reports, line) },
		poll:     5 * time.Millisecond,
		every:    time.Hour,
		first:    time.Hour,
		idleWait: 100 * time.Millisecond,
	}
	return u
}

func (u *windowsUpdaterFixture) stage(t *testing.T) updateRequest {
	t.Helper()
	bin, err := u.state.openBin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = bin.Close() }()
	rel, err := u.kit.source.Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	staged, err := u.kit.source.Stage(context.Background(), rel, bin)
	if err != nil {
		t.Fatal(err)
	}
	return newUpdateRequest(rel.Version, staged)
}

func TestWindowsUserNodeInstallsAStagedProgramOnlyWhenNoTurnRuns(t *testing.T) {
	u := newWindowsUpdaterFixture(t, "v1.2.3", "v1.2.4", true)
	request := u.stage(t)
	u.idle.Store(false)
	u.updater.idleWait = 30 * time.Millisecond
	if u.updater.install(context.Background(), request) {
		t.Fatal("installed while a turn ran")
	}
	u.unchanged()
	u.idle.Store(true)
	if !u.updater.install(context.Background(), request) {
		t.Fatalf("not installed: %v", u.reports)
	}
	for _, name := range []string{userProgramName, userKeeperName} {
		if got := u.read(name); got != newProgram {
			t.Errorf("%s = %q", name, got)
		}
	}
	if !u.paused.Load() {
		t.Error("turns were let in again before the restart")
	}
}

func TestWindowsUserNodeRefusesAStagedProgramThatIsNotTheOneRequested(t *testing.T) {
	u := newWindowsUpdaterFixture(t, "v1.2.3", "v1.2.4", true)
	request := u.stage(t)
	if err := os.WriteFile(filepath.Join(u.state.binDir(), updateStagedName), []byte("tampered"), 0o700); err != nil {
		t.Fatal(err)
	}
	if u.updater.install(context.Background(), request) {
		t.Fatal("installed a program that was not the checked one")
	}
	u.unchanged()
	if u.paused.Load() || u.resumed.Load() != 1 {
		t.Errorf("paused %v, resumed %d after a refused swap", u.paused.Load(), u.resumed.Load())
	}
}

func TestWindowsUserNodeRefusesARequestThatIsNotNewerOrNotFromTheInstalledCopy(t *testing.T) {
	u := newWindowsUpdaterFixture(t, "v1.2.4", "v1.2.4", true)
	request := u.stage(t)
	if u.updater.install(context.Background(), request) {
		t.Fatal("installed the same version")
	}
	u.updater.running = "v1.2.3"
	u.inCopy = false
	if u.updater.install(context.Background(), request) {
		t.Fatal("replaced programs this node does not run from")
	}
	u.unchanged()
}

func TestWindowsUserNodeDoesNotSwapWhileAnotherUpdateHoldsTheUpdateLock(t *testing.T) {
	u := newWindowsUpdaterFixture(t, "v1.2.3", "v1.2.4", true)
	request := u.stage(t)
	release, err := u.state.lockUpdate()
	if err != nil {
		t.Fatal(err)
	}
	if u.updater.install(context.Background(), request) {
		t.Fatal("swapped under another update's lock")
	}
	release()
	if u.paused.Load() {
		t.Error("turns stayed off")
	}
	u.unchanged()
	if !u.updater.install(context.Background(), request) {
		t.Fatalf("the swap failed after the lock was free: %v", u.reports)
	}
}

func TestWindowsUserNodeRequestIsConsumedAndServed(t *testing.T) {
	u := newWindowsUpdaterFixture(t, "v1.2.3", "v1.2.4", true)
	request := u.stage(t)
	if err := writeUpdateRequest(u.state, request); err != nil {
		t.Fatal(err)
	}
	if !u.updater.serveRequest(context.Background()) {
		t.Fatalf("the request was not served: %v", u.reports)
	}
	if _, found, _ := readUpdateRequest(u.state); found {
		t.Error("the request was left behind")
	}
	if err := u.state.policy().Replace(u.state.Path, updateRequestName, []byte("garbage")); err != nil {
		t.Fatal(err)
	}
	if u.updater.serveRequest(context.Background()) {
		t.Error("a garbage request was served")
	}
	if _, found, _ := readUpdateRequest(u.state); found {
		t.Error("a refused request was left behind")
	}
}

func TestWindowsUserNodeDailyCheckFollowsTheUpdatesSetting(t *testing.T) {
	for mode, want := range map[string]struct {
		installs bool
		says     bool
	}{
		UpdateOff:    {false, false},
		UpdateNotify: {false, true},
		UpdateAuto:   {true, false},
	} {
		t.Run(mode, func(t *testing.T) {
			u := newWindowsUpdaterFixture(t, "v1.2.3", "v1.2.4", true)
			u.mode = mode
			got := u.updater.checkAndInstall(context.Background())
			if got != want.installs {
				t.Fatalf("installed = %v, want %v (%v)", got, want.installs, u.reports)
			}
			said := len(u.reports) > 0 && strings.Contains(u.reports[0], "v1.2.4 is available")
			if said != want.says {
				t.Errorf("said = %v, want %v: %v", said, want.says, u.reports)
			}
			if !want.installs {
				u.unchanged()
			}
		})
	}
}

func TestWindowsUserNodeDailyCheckNeverInstallsAnUnsignedReleaseOrADowngradeByItself(t *testing.T) {
	for name, tc := range map[string]struct {
		running, offered string
		signed           bool
	}{
		"unsigned":  {"v1.2.3", "v1.2.4", false},
		"downgrade": {"v1.2.3", "v1.2.2", true},
		"dev build": {"dev", "v1.2.4", true},
	} {
		t.Run(name, func(t *testing.T) {
			u := newWindowsUpdaterFixture(t, tc.running, tc.offered, tc.signed)
			if u.updater.checkAndInstall(context.Background()) {
				t.Fatal("installed by itself")
			}
			u.unchanged()
			if extra := u.leftovers(); len(extra) != 0 {
				t.Errorf("left %v", extra)
			}
		})
	}
}

func TestWindowsUserServeEndsAfterAnUpdateSoTheKeeperStartsTheNewProgram(t *testing.T) {
	u := newWindowsUpdaterFixture(t, "v1.2.3", "v1.2.4", true)
	request := u.stage(t)
	if err := writeUpdateRequest(u.state, request); err != nil {
		t.Fatal(err)
	}
	host, _ := windowsUserHost(u.state)
	host.updater = func(quiesce func() (func(), bool)) *nodeUpdater {
		u.updater.quiesce = quiesce
		return u.updater
	}
	opts := NodeOptions{state: u.state}
	done := make(chan error, 1)
	go func() { done <- serveUserMode(t.Context(), opts, host) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve ended with %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("serve stayed up after the update: %v", u.reports)
	}
	if got := u.read(userProgramName); got != newProgram {
		t.Errorf("the program is %q", got)
	}
}

func TestWindowsKeeperPutsTheProgramBackWhenAnUpdateWasInterruptedAndRemovesOldOnlyAfterAHealthyRun(t *testing.T) {
	f := newWindowsUpdateFixture(t, "v1.2.3", "v1.2.4", true)
	dir := f.state.binDir()
	if err := os.Rename(filepath.Join(dir, userProgramName), filepath.Join(dir, userProgramName+update.WindowsOldSufx)); err != nil {
		t.Fatal(err)
	}
	h := f.keeperHost()
	h.maintainPrograms(false)
	if got := f.read(userProgramName); got != oldProgram {
		t.Fatalf("the program is %q after the repair", got)
	}
	if err := os.WriteFile(filepath.Join(dir, userProgramName+update.WindowsOldSufx), []byte("older"), 0o700); err != nil {
		t.Fatal(err)
	}
	h.maintainPrograms(false)
	if got := f.read(userProgramName + update.WindowsOldSufx); got != "older" {
		t.Errorf("the old program was removed before a healthy run: %q", got)
	}
	h.maintainPrograms(true)
	if _, err := os.Lstat(filepath.Join(dir, userProgramName+update.WindowsOldSufx)); err == nil {
		t.Error("the old program is still there after a healthy run")
	}
	if got := f.read(userProgramName); got != oldProgram {
		t.Errorf("the program is %q", got)
	}
}

func TestWindowsKeeperLeavesAFolderThatIsNotPrivateAlone(t *testing.T) {
	f := newWindowsUpdateFixture(t, "v1.2.3", "v1.2.4", true)
	dir := f.state.binDir()
	if err := os.Rename(filepath.Join(dir, userProgramName), filepath.Join(dir, userProgramName+update.WindowsOldSufx)); err != nil {
		t.Fatal(err)
	}
	widenToEveryone(t, dir)
	f.keeperHost().maintainPrograms(true)
	if _, err := os.Lstat(filepath.Join(dir, userProgramName)); err == nil {
		t.Error("the keeper changed a folder that is not private")
	}
}

func TestWindowsUserInstallAndUninstallWaitForAnUpdateInProgress(t *testing.T) {
	i, _ := testInstaller(t)
	if err := i.install(); err != nil {
		t.Fatal(err)
	}
	release, err := i.state.lockUpdate()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := i.install(); !errors.Is(err, errUpdateBusy) {
		t.Errorf("install during an update: %v", err)
	}
	if err := i.uninstall(false); !errors.Is(err, errUpdateBusy) {
		t.Errorf("uninstall during an update: %v", err)
	}
	if err := openable(i.state.policy(), i.binDir(), userProgramName); err != nil {
		t.Errorf("a refused uninstall removed the program: %v", err)
	}
}
