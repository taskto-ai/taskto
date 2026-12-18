package nodes

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/nodes/update"
)

const (
	oldProgram = "the program"
	oldKeeper  = "the keeper"
	newProgram = "the new program"
)

func testPair(t *testing.T, state *NodeState, program, keeper string) string {
	t.Helper()
	source := t.TempDir()
	for name, body := range map[string]string{userProgramName: program, userKeeperName: keeper} {
		if err := os.WriteFile(filepath.Join(source, name), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	id, err := userInstaller{userHost: userHost{state: state}}.copyPrograms(filepath.Join(source, userProgramName), filepath.Join(source, userKeeperName))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func idOf(t *testing.T, program, keeper string) string {
	t.Helper()
	return pairID(sumText(program), sumText(keeper))
}

func sumText(text string) string {
	dir, err := os.MkdirTemp("", "sum")
	if err != nil {
		return ""
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "x")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		return ""
	}
	sum, _ := hashFile(path)
	return sum
}

type windowsUpdateFixture struct {
	t       *testing.T
	state   *NodeState
	kit     *releaseKit
	host    userUpdateHost
	out     bytes.Buffer
	asked   []string
	sourced atomic.Int64
	oldID   string
}

func newWindowsUpdateFixture(t *testing.T, running, offered string, signed bool) *windowsUpdateFixture {
	t.Helper()
	state := windowsUserState(t)
	host, _ := windowsUserHost(state)
	f := &windowsUpdateFixture{t: t, state: state, kit: newReleaseKit(t, offered, newProgram, signed)}
	f.oldID = testPair(t, state, oldProgram, oldKeeper)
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

func (f *windowsUpdateFixture) newID() string { return idOf(f.t, newProgram, newProgram) }

func (f *windowsUpdateFixture) active() string {
	id, err := f.state.readPointer()
	if err != nil {
		return "<" + err.Error() + ">"
	}
	return id
}

func (f *windowsUpdateFixture) read(id, name string) string {
	body, err := os.ReadFile(filepath.Join(f.state.pairDir(id), name))
	if err != nil {
		return "<" + err.Error() + ">"
	}
	return string(body)
}

func (f *windowsUpdateFixture) unchanged() {
	f.t.Helper()
	if got := f.active(); got != f.oldID {
		f.t.Errorf("the active pair is %s", got)
	}
	if err := f.state.verifyPair(f.oldID); err != nil {
		f.t.Errorf("the old pair is not intact: %v", err)
	}
}

func (f *windowsUpdateFixture) entries() []string {
	entries, err := os.ReadDir(f.state.binDir())
	if err != nil {
		f.t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func (f *windowsUpdateFixture) leftovers() []string {
	var extra []string
	for _, name := range f.entries() {
		if name != f.oldID && name != pointerName && name != userLauncherName {
			extra = append(extra, name)
		}
	}
	return extra
}

func (f *windowsUpdateFixture) keeperHost(own string) keeperHost {
	return keeperHost{
		state:   f.state,
		program: func() (string, error) { return filepath.Join(f.state.pairDir(own), userProgramName), nil },
		current: f.state.readPointer,
		launch:  func(string) error { return nil },
	}
}

func TestWindowsUserUpdateSwitchesToANewVerifiedPairAndKeepsTheOldOneBesideIt(t *testing.T) {
	f := newWindowsUpdateFixture(t, "v1.2.3", "v1.2.4", true)
	if err := updateUserOn(context.Background(), f.host, false); err != nil {
		t.Fatal(err)
	}
	newID := f.newID()
	if got := f.active(); got != newID {
		t.Fatalf("the active pair is %s, want %s", got, newID)
	}
	for _, id := range []string{newID, f.oldID} {
		if err := f.state.verifyPair(id); err != nil {
			t.Errorf("%s: %v", id, err)
		}
	}
	if got := f.read(newID, userKeeperName); got != newProgram {
		t.Errorf("the new keeper is %q", got)
	}
	if got := f.read(f.oldID, userProgramName); got != oldProgram {
		t.Errorf("the old program is %q", got)
	}
	if extra := f.leftovers(); len(extra) != 1 || extra[0] != newID {
		t.Errorf("the program folder holds %v", f.entries())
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

func TestWindowsUserUpdateEntryRefusesBeforeItTouchesTheState(t *testing.T) {
	refused := errors.New("elevated")
	opened := false
	open := func() (*NodeState, error) {
		opened = true
		return nil, errors.New("opened")
	}
	for _, checkOnly := range []bool{false, true} {
		err := updateUserEntry(func() error { return refused }, open, "v1.2.3", checkOnly, strings.NewReader(""), &bytes.Buffer{})
		if !errors.Is(err, refused) || opened {
			t.Fatalf("check only %v: err %v, state opened %v", checkOnly, err, opened)
		}
	}
}

func TestWindowsUserRealUpdateRefusesTheElevatedRunnerBeforeTheState(t *testing.T) {
	if AdmitUser() == nil {
		t.Skip("the test process is not elevated")
	}
	for _, checkOnly := range []bool{false, true} {
		if err := UpdateUserNode("v1.2.3", checkOnly, strings.NewReader(""), &bytes.Buffer{}); err == nil {
			t.Fatalf("an elevated update was allowed (check only %v)", checkOnly)
		}
	}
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

func TestWindowsUserUpdateRefusesAWrongArchiveBeforeItSwitchesAnything(t *testing.T) {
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
	if got := f.active(); got != f.newID() {
		t.Errorf("the confirmed update left %s active", got)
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
	if err := f.state.policy().Remove(f.state.binDir(), pointerName); err != nil {
		t.Fatal(err)
	}
	if err := updateUserOn(context.Background(), f.host, false); !errors.Is(err, errUpdateNoProgram) {
		t.Fatalf("update: %v", err)
	}
}

func TestWindowsUserUpdateInterruptedAtEveryStepLeavesOnlyAWholeVerifiedPairOnTheStartupPath(t *testing.T) {
	for _, step := range []string{"name", "verify", "promote", "switch", "done"} {
		t.Run(step, func(t *testing.T) {
			f := newWindowsUpdateFixture(t, "v1.2.3", "v1.2.4", true)
			cut := errors.New("cut here")
			f.host.step = func(at string) error {
				if at == step {
					return cut
				}
				return nil
			}
			if err := updateUserOn(context.Background(), f.host, false); !errors.Is(err, cut) {
				t.Fatalf("err = %v", err)
			}
			keeper := f.keeperHost(f.oldID)
			next, err := keeper.startTarget()
			if err != nil {
				t.Fatalf("the startup path refused the old pair: %v", err)
			}
			run := f.oldID
			if next != "" {
				run = next
			}
			if run != f.oldID && run != f.newID() {
				t.Fatalf("the startup path runs %s", run)
			}
			if err := f.state.verifyPair(run); err != nil {
				t.Fatalf("the pair the startup path runs is not whole: %v", err)
			}
			if got, want := next != "", step == "done"; got != want {
				t.Errorf("handover to %q after a cut at %s", next, step)
			}
			f.host.step = nil
			if err := updateUserOn(context.Background(), f.host, false); err != nil {
				t.Fatalf("retry: %v", err)
			}
			if got := f.active(); got != f.newID() {
				t.Errorf("after the retry the active pair is %s", got)
			}
			if err := f.state.verifyPair(f.newID()); err != nil {
				t.Errorf("after the retry: %v", err)
			}
		})
	}
}

func TestWindowsUserUpdateRefusesAStagedProgramThatChangedAfterItWasChecked(t *testing.T) {
	f := newWindowsUpdateFixture(t, "v1.2.3", "v1.2.4", true)
	f.host.step = func(at string) error {
		if at != "verify" {
			return nil
		}
		entries, err := os.ReadDir(f.state.binDir())
		if err != nil {
			return err
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), stagingPrefix) {
				return os.WriteFile(filepath.Join(f.state.binDir(), e.Name(), userKeeperName), []byte("tampered"), 0o700)
			}
		}
		return errors.New("no staging folder")
	}
	err := updateUserOn(context.Background(), f.host, false)
	if !errors.Is(err, errPairHashes) {
		t.Fatalf("err = %v", err)
	}
	f.unchanged()
	if extra := f.leftovers(); len(extra) != 0 {
		t.Errorf("a refused update left %v", extra)
	}
}

func TestWindowsUserStartupNeverHandsOverToOrRunsAMixedOrLinkedPair(t *testing.T) {
	f := newWindowsUpdateFixture(t, "v1.2.3", "v1.2.4", true)
	otherID := testPair(t, f.state, "another program", "another keeper")
	if err := f.state.writePointer(otherID); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.state.pairDir(otherID), userKeeperName), []byte(oldKeeper), 0o700); err != nil {
		t.Fatal(err)
	}
	if next, err := f.keeperHost(f.oldID).startTarget(); err != nil || next != "" {
		t.Fatalf("handed over to a mixed pair: %q %v", next, err)
	}
	if _, err := f.keeperHost(otherID).startTarget(); !errors.Is(err, errKeeperUntrusted) {
		t.Fatalf("a keeper ran from a mixed pair: %v", err)
	}
	if err := f.state.writePointer(f.oldID); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "second-name.exe")
	if err := os.Link(filepath.Join(f.state.pairDir(f.oldID), userProgramName), link); err != nil {
		t.Skip("hard links are not available here")
	}
	if _, err := f.keeperHost(f.oldID).startTarget(); !errors.Is(err, errKeeperUntrusted) {
		t.Fatalf("a keeper ran a program with two names: %v", err)
	}
}

func TestWindowsKeeperHandsOverToTheVerifiedPairAfterAnUpdateAndReleasesItsLock(t *testing.T) {
	f := newWindowsUpdateFixture(t, "v1.2.3", "v1.2.4", true)
	if err := updateUserOn(context.Background(), f.host, false); err != nil {
		t.Fatal(err)
	}
	var launched string
	h := f.keeperHost(f.oldID)
	h.privileges = func() error { return nil }
	h.launch = func(id string) error {
		launched = id
		lock, err := f.state.policy().Lock(f.state.Path, keeperLockName)
		if err != nil {
			t.Errorf("the keeper still held its lock when it started the next one: %v", err)
			return nil
		}
		_ = lock.Close()
		return nil
	}
	if err := runKeeper(context.Background(), h); err != nil {
		t.Fatal(err)
	}
	if launched != f.newID() {
		t.Fatalf("launched %q, want %q", launched, f.newID())
	}
}

func TestWindowsKeeperSettlesOnlyInTheActivePairAndRemovesTheOthersButNeverTheLauncher(t *testing.T) {
	f := newWindowsUpdateFixture(t, "v1.2.3", "v1.2.4", true)
	if err := updateUserOn(context.Background(), f.host, false); err != nil {
		t.Fatal(err)
	}
	newID := f.newID()
	if err := os.WriteFile(f.state.launcherPath(), []byte("the launcher"), 0o700); err != nil {
		t.Fatal(err)
	}
	old := f.keeperHost(f.oldID)
	if !old.settle() {
		t.Fatal("the outgoing keeper had nothing to do and said it was not done")
	}
	if _, err := os.Lstat(f.state.pairDir(f.oldID)); err != nil {
		t.Fatalf("the outgoing keeper removed its own pair: %v", err)
	}
	if _, err := os.Lstat(f.state.pairDir(newID)); err != nil {
		t.Fatalf("the outgoing keeper removed the new pair: %v", err)
	}
	fresh := f.keeperHost(newID)
	release, err := f.state.lockUpdate()
	if err != nil {
		t.Fatal(err)
	}
	if fresh.settle() {
		t.Error("settle said it was done while an update held the lock")
	}
	release()
	if _, err := os.Lstat(f.state.pairDir(f.oldID)); err != nil {
		t.Fatal("cleanup ran while an update held the lock")
	}
	if !fresh.settle() {
		t.Fatal("settle did not finish with the lock free")
	}
	if _, err := os.Lstat(f.state.pairDir(f.oldID)); err == nil {
		t.Error("the old pair is still there after the new keeper settled")
	}
	if err := f.state.verifyPair(newID); err != nil {
		t.Errorf("the new pair: %v", err)
	}
	if _, err := os.Lstat(f.state.launcherPath()); err != nil {
		t.Errorf("settling removed the launcher the startup entry points at: %v", err)
	}
}

func TestWindowsUserUpdateAsksARunningNodeAndStagesNothingItself(t *testing.T) {
	f := newWindowsUpdateFixture(t, "v1.2.3", "v1.2.4", false)
	release, err := f.host.lockServe()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := updateUserOn(context.Background(), f.host, false); err != nil {
		t.Fatal(err)
	}
	f.unchanged()
	rel, err := f.kit.source.Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	request, found, err := readUpdateRequest(f.state)
	if err != nil || !found || request != (updateRequest{Version: "v1.2.4", Consent: rel.File.SHA256}) {
		t.Fatalf("the request is %+v found %v err %v", request, found, err)
	}
	if extra := f.leftovers(); len(extra) != 0 {
		t.Errorf("the updater staged %v for a node that fetches its own", extra)
	}
}

func TestWindowsUserUpdateRequestIsReadStrictly(t *testing.T) {
	state := windowsUserState(t)
	policy := state.policy()
	if _, found, err := readUpdateRequest(state); found || err != nil {
		t.Fatalf("no request: found %v err %v", found, err)
	}
	good := updateRequest{Version: "v1.2.4", Consent: strings.Repeat("a", 64)}
	if err := writeUpdateRequest(state, good); err != nil {
		t.Fatal(err)
	}
	got, found, err := readUpdateRequest(state)
	if err != nil || !found || got != good {
		t.Fatalf("read %+v found %v err %v", got, found, err)
	}
	for name, body := range map[string]string{
		"garbage":              "garbage",
		"an unknown":           `{"version":"v1.2.4","extra":1}`,
		"old hash and consent": `{"version":"v1.2.4","sha256":"` + strings.Repeat("a", 64) + `","consent":"` + strings.Repeat("a", 64) + `"}`,
		"a short old hash":     `{"version":"v1.2.4","sha256":"abc"}`,
		"a bad version":        `{"version":"latest"}`,
		"a bad consent":        `{"version":"v1.2.4","consent":"zz"}`,
		"two objects":          `{"version":"v1.2.4"}{}`,
		"too large":            strings.Repeat(" ", updateRequestMax+1),
	} {
		if err := policy.Replace(state.Path, updateRequestName, []byte(body)); err != nil {
			t.Fatal(err)
		}
		if _, found, err := readUpdateRequest(state); !found || err == nil {
			t.Errorf("%s: found %v err %v", name, found, err)
		}
	}
	if err := policy.Replace(state.Path, updateRequestName, []byte(`{"version":"v1.2.4"}`)); err != nil {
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
		program: u.state.openTarget,
		busy:    programBusy,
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

func TestWindowsUserNodeInstallsAReleaseOnlyWhenNoTurnRuns(t *testing.T) {
	u := newWindowsUpdaterFixture(t, "v1.2.3", "v1.2.4", true)
	request := updateRequest{Version: "v1.2.4"}
	u.idle.Store(false)
	u.updater.idleWait = 30 * time.Millisecond
	if u.updater.install(context.Background(), request) {
		t.Fatal("installed while a turn ran")
	}
	u.unchanged()
	if extra := u.leftovers(); len(extra) != 0 {
		t.Errorf("a waiting update left %v", extra)
	}
	u.idle.Store(true)
	if !u.updater.install(context.Background(), request) {
		t.Fatalf("not installed: %v", u.reports)
	}
	if got := u.active(); got != u.newID() {
		t.Errorf("the active pair is %s", got)
	}
	if !u.paused.Load() {
		t.Error("turns were let in again before the restart")
	}
}

func TestWindowsUserNodeHoldsTurnsOffAcrossTheSwitchAndLetsGoWhenItFails(t *testing.T) {
	u := newWindowsUpdaterFixture(t, "v1.2.3", "v1.2.4", true)
	cut := errors.New("cut")
	u.updater.step = func(at string) error {
		if at == "switch" {
			if !u.paused.Load() {
				t.Error("turns were admitted during the switch")
			}
			return cut
		}
		return nil
	}
	if u.updater.install(context.Background(), updateRequest{Version: "v1.2.4"}) {
		t.Fatal("the cut switch reported success")
	}
	if u.paused.Load() || u.resumed.Load() != 1 {
		t.Errorf("paused %v, resumed %d after a failed switch", u.paused.Load(), u.resumed.Load())
	}
	u.unchanged()
}

func TestWindowsUserNodeRefusesARequestTheSignedManifestDoesNotBack(t *testing.T) {
	u := newWindowsUpdaterFixture(t, "v1.2.3", "v1.2.4", true)
	for _, version := range []string{"v1.2.5", "v9.9.9"} {
		if u.updater.install(context.Background(), updateRequest{Version: version}) {
			t.Fatalf("installed %s that the manifest does not offer", version)
		}
	}
	u.kit.files[update.SignatureName] = []byte("not a signature")
	if u.updater.install(context.Background(), updateRequest{Version: "v1.2.4"}) {
		t.Fatal("installed under a bad signature")
	}
	u.unchanged()
}

func TestWindowsUserNodeInstallsAnUnsignedReleaseOnlyForTheConsentOfTheArchiveItWasAsked(t *testing.T) {
	u := newWindowsUpdaterFixture(t, "v1.2.3", "v1.2.4", false)
	rel, err := u.kit.source.Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for name, consent := range map[string]string{"none": "", "another archive": strings.Repeat("0", 64)} {
		if u.updater.install(context.Background(), updateRequest{Version: rel.Version, Consent: consent}) {
			t.Fatalf("installed an unsigned release with %s consent", name)
		}
	}
	u.unchanged()
	if !u.updater.install(context.Background(), updateRequest{Version: rel.Version, Consent: rel.File.SHA256}) {
		t.Fatalf("a confirmed unsigned release was not installed: %v", u.reports)
	}
}

func TestWindowsUserNodeRefusesARequestThatIsNotNewerOrNotFromTheInstalledCopy(t *testing.T) {
	u := newWindowsUpdaterFixture(t, "v1.2.4", "v1.2.4", true)
	if u.updater.install(context.Background(), updateRequest{Version: "v1.2.4"}) {
		t.Fatal("installed the same version")
	}
	u.updater.running = "v1.2.3"
	u.inCopy = false
	if u.updater.install(context.Background(), updateRequest{Version: "v1.2.4"}) {
		t.Fatal("replaced programs this node does not run from")
	}
	u.unchanged()
}

func TestWindowsUserNodeLeavesARequestPendingWhileAnUpdateHoldsTheUpdateLock(t *testing.T) {
	u := newWindowsUpdaterFixture(t, "v1.2.3", "v1.2.4", true)
	if err := writeUpdateRequest(u.state, updateRequest{Version: "v1.2.4"}); err != nil {
		t.Fatal(err)
	}
	release, err := u.state.lockUpdate()
	if err != nil {
		t.Fatal(err)
	}
	if u.updater.serveRequest(context.Background()) {
		t.Fatal("swapped under another update's lock")
	}
	if _, found, _ := readUpdateRequest(u.state); !found {
		t.Fatal("the request was lost while the lock was held")
	}
	release()
	u.unchanged()
	if !u.updater.serveRequest(context.Background()) {
		t.Fatalf("the request was not served once the lock was free: %v", u.reports)
	}
	if _, found, _ := readUpdateRequest(u.state); found {
		t.Error("the request was left behind")
	}
}

func TestWindowsUserNodeRetiresAGarbageRequest(t *testing.T) {
	u := newWindowsUpdaterFixture(t, "v1.2.3", "v1.2.4", true)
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
	if err := writeUpdateRequest(u.state, updateRequest{Version: "v1.2.4"}); err != nil {
		t.Fatal(err)
	}
	host, _ := windowsUserHost(u.state)
	host.updater = func(quiesce func() (func(), bool)) *nodeUpdater {
		u.updater.quiesce = quiesce
		return u.updater
	}
	done := make(chan error, 1)
	go func() { done <- serveUserMode(t.Context(), NodeOptions{state: u.state}, host) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve ended with %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("serve stayed up after the update: %v", u.reports)
	}
	if got := u.active(); got != u.newID() {
		t.Errorf("the active pair is %s", got)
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
	if _, err := i.state.activePath(userProgramName); err != nil {
		t.Errorf("a refused uninstall removed the pointer: %v", err)
	}
}

func TestWindowsUserNodeCallsOnlySharingAndLockViolationsABusyProgram(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		busy bool
	}{
		"sharing violation": {windows.ERROR_SHARING_VIOLATION, true},
		"lock violation":    {windows.ERROR_LOCK_VIOLATION, true},
		"access denied":     {windows.ERROR_ACCESS_DENIED, false},
		"not found":         {windows.ERROR_FILE_NOT_FOUND, false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := programBusy(tc.err); got != tc.busy {
				t.Errorf("programBusy = %v", got)
			}
		})
	}
}
