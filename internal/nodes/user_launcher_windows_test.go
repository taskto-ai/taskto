package nodes

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/nodes/update"
)

func recordKeeperStart() int {
	exe, err := os.Executable()
	if err != nil {
		return 3
	}
	if os.WriteFile(os.Getenv("TASKTO_TEST_KEEP_RECORD"), []byte(exe), 0o600) != nil {
		return 3
	}
	return 0
}

func runTarget(t *testing.T, value string) string {
	t.Helper()
	rest, ok := strings.CutPrefix(value, `"`)
	if !ok {
		t.Fatalf("the startup entry %q does not quote its program", value)
	}
	path, command, ok := strings.Cut(rest, `" `)
	if !ok || command != keeperArgument {
		t.Fatalf("the startup entry %q is not a program and %q", value, keeperArgument)
	}
	return path
}

func startRunTarget(t *testing.T, i userInstaller) string {
	t.Helper()
	value, err := i.entry.get()
	if err != nil {
		t.Fatalf("no startup entry: %v", err)
	}
	target := runTarget(t, value)
	record := filepath.Join(t.TempDir(), "started.txt")
	t.Setenv("TASKTO_TEST_KEEP_RECORD", record)
	if err := launchProgram(target, i.state.owner, ""); err != nil {
		t.Fatalf("the startup entry's program could not be started: %v", err)
	}
	var started string
	eventuallyWithin(t, 20*time.Second, "the program the startup entry names to run", func() bool {
		data, err := os.ReadFile(record)
		started = string(data)
		return err == nil && started != ""
	})
	return started
}

func exePair(t *testing.T, state *NodeState, tag string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, userProgramName), append(body[:len(body):len(body)], tag...), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, userKeeperName), []byte("keeper "+tag), 0o700); err != nil {
		t.Fatal(err)
	}
	id, err := userInstaller{userHost: userHost{state: state}}.copyPrograms(filepath.Join(source, userProgramName), filepath.Join(source, userKeeperName))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func launcherHost(state *NodeState, launched *[]string) keeperHost {
	return keeperHost{
		state:      state,
		privileges: func() error { return nil },
		resolve:    func() (string, error) { return state.resolvePair(true) },
		launch: func(id string) error {
			*launched = append(*launched, id)
			return nil
		},
	}
}

func TestWindowsUserFirstInstallLeavesAStartupEntryThatRunsTheStableLauncherAndTheLauncherFindsThePair(t *testing.T) {
	i, probe := testInstaller(t)
	if err := i.install(); err != nil {
		t.Fatal(err)
	}
	value, err := i.entry.get()
	if err != nil || runTarget(t, value) != i.state.launcherPath() {
		t.Fatalf("the startup entry is %q (%v), want the launcher %s", value, err, i.state.launcherPath())
	}
	if len(probe.launched) != 1 || probe.launched[0] != i.state.launcherPath() {
		t.Fatalf("the install started %v", probe.launched)
	}
	if started := startRunTarget(t, i); !strings.EqualFold(filepath.Base(started), userLauncherName) {
		t.Fatalf("the startup entry started %q", started)
	}
	var launched []string
	if err := runLauncher(launcherHost(i.state, &launched)); err != nil {
		t.Fatal(err)
	}
	id, err := i.state.readPointer()
	if err != nil || len(launched) != 1 || launched[0] != id {
		t.Fatalf("the launcher started %v, the active pair is %q (%v)", launched, id, err)
	}
}

func TestWindowsUserAnUpdateNeverChangesWhereTheStartupEntryPoints(t *testing.T) {
	i, _ := testInstaller(t)
	if err := i.install(); err != nil {
		t.Fatal(err)
	}
	before, _ := i.entry.get()
	f := &windowsUpdateFixture{t: t, state: i.state, kit: newReleaseKit(t, "v1.2.4", newProgram, true)}
	f.host = userUpdateHost{
		userHost: i.userHost, running: "v1.2.3", out: &strings.Builder{},
		source:    func() (update.Source, error) { return f.kit.source, nil },
		terminal:  func() bool { return true },
		installed: func() (string, error) { return "v1.2.3", nil },
		confirm:   func(string) bool { return true },
	}
	if err := updateUserOn(context.Background(), f.host, false); err != nil {
		t.Fatal(err)
	}
	if after, _ := i.entry.get(); after != before {
		t.Fatalf("the update moved the startup entry from %q to %q", before, after)
	}
	var launched []string
	if err := runLauncher(launcherHost(i.state, &launched)); err != nil || len(launched) != 1 || launched[0] != f.newID() {
		t.Fatalf("the launcher started %v after the update (%v)", launched, err)
	}
	old := keeperHost{state: i.state, current: i.state.readPointer, program: func() (string, error) {
		return filepath.Join(i.state.pairDir(f.newID()), userProgramName), nil
	}}
	eventuallyWithin(t, 10*time.Second, "the old pair to be removed", old.settle)
	if err := runLauncher(launcherHost(i.state, &launched)); err != nil || launched[len(launched)-1] != f.newID() {
		t.Fatalf("the launcher after the old pair was removed: %v %v", launched, err)
	}
	if after, _ := i.entry.get(); after != before {
		t.Fatalf("settling moved the startup entry to %q", after)
	}
}

func TestWindowsUserInstallOverTheFlatLayoutMovesTheStartupEntryToTheLauncherAndRemovesTheFlatPrograms(t *testing.T) {
	i, _ := testInstaller(t)
	exe, keeper, err := i.source()
	if err != nil {
		t.Fatal(err)
	}
	policy := i.state.policy()
	if err := policy.EnsureDir(i.binDir()); err != nil {
		t.Fatal(err)
	}
	if err := copyProgram(policy, i.binDir(), userProgramName, exe); err != nil {
		t.Fatal(err)
	}
	if err := copyProgram(policy, i.binDir(), userKeeperName, keeper); err != nil {
		t.Fatal(err)
	}
	flat := filepath.Join(i.binDir(), userKeeperName)
	if err := i.entry.set(`"` + flat + `" ` + keeperArgument); err != nil {
		t.Fatal(err)
	}
	if err := i.install(); err != nil {
		t.Fatal(err)
	}
	value, _ := i.entry.get()
	if runTarget(t, value) != i.state.launcherPath() {
		t.Fatalf("the startup entry is still %q", value)
	}
	for _, name := range []string{userProgramName, userKeeperName} {
		if _, err := os.Lstat(filepath.Join(i.binDir(), name)); err == nil {
			t.Errorf("the flat %s was left in the program folder", name)
		}
	}
	if started := startRunTarget(t, i); !strings.EqualFold(filepath.Base(started), userLauncherName) {
		t.Fatalf("the startup entry started %q", started)
	}
	if checked, err := i.checkProgram(); !checked || err != nil {
		t.Fatalf("the migrated install does not check out: %v", err)
	}
}

func TestWindowsUserInstallPublishesTheProgramsAndTheStartupEntryUnderTheSameLocks(t *testing.T) {
	i, _ := testInstaller(t)
	seen := map[string]bool{}
	i.step = func(name string) error {
		seen[name] = true
		if _, err := i.state.lockUpdate(); !errors.Is(err, errUpdateBusy) {
			t.Errorf("at %s the update lock was free: %v", name, err)
		}
		if !keeperRunning(i.keeper) {
			t.Errorf("at %s the keeper lock was free", name)
		}
		if err := i.uninstall(false); err == nil {
			t.Errorf("at %s an uninstall ran beside the install", name)
		}
		if name == "registered" {
			if value, err := i.entry.get(); err != nil || runTarget(t, value) != i.state.launcherPath() {
				t.Errorf("at %s the startup entry is %q (%v)", name, value, err)
			}
		}
		return nil
	}
	if err := i.install(); err != nil {
		t.Fatal(err)
	}
	if !seen["published"] || !seen["registered"] {
		t.Fatalf("the steps seen: %v", seen)
	}
}

func TestWindowsUserInstallCutBetweenPublishingAndRegisteringIsFinishedByTheNextInstall(t *testing.T) {
	for _, step := range []string{"published", "registered"} {
		t.Run(step, func(t *testing.T) {
			i, probe := testInstaller(t)
			cut := errors.New("power cut")
			i.step = func(name string) error {
				if name == step {
					return cut
				}
				return nil
			}
			if err := i.install(); !errors.Is(err, cut) {
				t.Fatalf("install: %v", err)
			}
			if len(probe.launched) != 0 {
				t.Fatalf("a cut install started %v", probe.launched)
			}
			if id, err := i.state.readPointer(); err != nil || i.state.verifyPair(id) != nil {
				t.Fatalf("the cut left no whole pair behind: %v", err)
			}
			_, entryErr := i.entry.get()
			if (entryErr == nil) != (step == "registered") {
				t.Fatalf("the startup entry after a cut at %s: %v", step, entryErr)
			}
			held, err := i.state.policy().Lock(i.state.Path, keeperLockName)
			if err != nil {
				t.Fatal(err)
			}
			if out, err := doctorOutput(t, i); step == "published" && (err == nil || !strings.Contains(out, "failed service\n")) {
				t.Fatalf("doctor did not report the unfinished install:\n%s", out)
			}
			_ = held.Close()
			i.step = nil
			if err := i.install(); err != nil {
				t.Fatal(err)
			}
			if value, err := i.entry.get(); err != nil || runTarget(t, value) != i.state.launcherPath() {
				t.Fatalf("the next install left the startup entry %q (%v)", value, err)
			}
		})
	}
}

func TestWindowsUserAUninstallAfterACutInstallLeavesNothingToStart(t *testing.T) {
	i, _ := testInstaller(t)
	cut := errors.New("power cut")
	i.step = func(name string) error {
		if name == "registered" {
			return cut
		}
		return nil
	}
	if err := i.install(); !errors.Is(err, cut) {
		t.Fatalf("install: %v", err)
	}
	i.step = nil
	if err := i.uninstall(false); err != nil {
		t.Fatal(err)
	}
	if _, err := i.entry.get(); err == nil {
		t.Fatal("a startup entry survived the uninstall")
	}
	if left, err := os.ReadDir(i.binDir()); err != nil || len(left) != 0 {
		t.Fatalf("the program folder holds %v (%v)", left, err)
	}
}

func TestWindowsUserLauncherFallsBackToARetainedVerifiedPairWhenTheActiveOneDoesNotVerify(t *testing.T) {
	cases := map[string]func(f *windowsUpdateFixture){
		"the new pair's folder never reached the disk": func(f *windowsUpdateFixture) {
			if err := os.RemoveAll(f.state.pairDir(f.newID())); err != nil {
				f.t.Fatal(err)
			}
		},
		"a member of the new pair is missing": func(f *windowsUpdateFixture) {
			if err := os.Remove(filepath.Join(f.state.pairDir(f.newID()), userKeeperName)); err != nil {
				f.t.Fatal(err)
			}
		},
		"a member of the new pair is another file": func(f *windowsUpdateFixture) {
			if err := os.WriteFile(filepath.Join(f.state.pairDir(f.newID()), userProgramName), []byte("another"), 0o700); err != nil {
				f.t.Fatal(err)
			}
		},
	}
	for name, damage := range cases {
		t.Run(name, func(t *testing.T) {
			f := newWindowsUpdateFixture(t, "v1.2.3", "v1.2.4", true)
			if err := updateUserOn(context.Background(), f.host, false); err != nil {
				t.Fatal(err)
			}
			if f.active() != f.newID() {
				t.Fatalf("the update did not switch: %s", f.active())
			}
			damage(f)
			var launched []string
			if err := runLauncher(launcherHost(f.state, &launched)); err != nil {
				t.Fatal(err)
			}
			if len(launched) != 1 || launched[0] != f.oldID {
				t.Fatalf("the launcher started %v, want the retained pair %s", launched, f.oldID)
			}
			if f.active() != f.oldID {
				t.Errorf("the pointer was left at %s", f.active())
			}
		})
	}
}

func TestWindowsUserLauncherLeavesThePointerAloneWhileAnUpdateHoldsTheLockAndRefusesWhenNoPairVerifies(t *testing.T) {
	f := newWindowsUpdateFixture(t, "v1.2.3", "v1.2.4", true)
	if err := os.RemoveAll(f.state.pairDir(f.oldID)); err != nil {
		t.Fatal(err)
	}
	if err := f.state.policy().Replace(f.state.binDir(), pointerName, []byte("nonsense\n")); err != nil {
		t.Fatal(err)
	}
	var launched []string
	if err := runLauncher(launcherHost(f.state, &launched)); !errors.Is(err, errNoPair) || len(launched) != 0 {
		t.Fatalf("with no pair: %v %v", err, launched)
	}
	id := testPair(t, f.state, "another program", "another keeper")
	if err := f.state.policy().Replace(f.state.binDir(), pointerName, []byte("nonsense\n")); err != nil {
		t.Fatal(err)
	}
	release, err := f.state.lockUpdate()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := runLauncher(launcherHost(f.state, &launched)); err != nil || len(launched) != 1 || launched[0] != id {
		t.Fatalf("the launcher started %v (%v)", launched, err)
	}
	if _, err := f.state.readPointer(); err == nil {
		t.Fatal("the launcher rewrote the pointer while an update held the lock")
	}
}

func TestWindowsKeeperSettlesWhileTheNodeKeepsRunningAndRetriesAfterABusyUpdateLock(t *testing.T) {
	state := windowsUserState(t)
	oldID := exePair(t, state, "old")
	curID := exePair(t, state, "current")
	busy, err := state.lockUpdate()
	if err != nil {
		t.Fatal(err)
	}
	h := keeperHost{
		state:      state,
		privileges: func() error { return nil },
		program:    func() (string, error) { return filepath.Join(state.pairDir(curID), userProgramName), nil },
		args:       []string{"keeper-stub"},
		first:      time.Millisecond,
		limit:      5 * time.Millisecond,
		healthy:    300 * time.Millisecond,
		retry:      50 * time.Millisecond,
		current:    state.readPointer,
		launch:     func(string) error { return errors.New("a handover to the pair that already runs") },
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- runKeeper(ctx, h) }()
	node := waitKeeperPID(t, state, 0)
	time.Sleep(900 * time.Millisecond)
	if _, err := os.Lstat(state.pairDir(oldID)); err != nil {
		t.Fatalf("the old pair was removed while an update held the lock: %v", err)
	}
	busy()
	eventuallyWithin(t, 10*time.Second, "the running node's keeper to remove the old pair", func() bool {
		_, err := os.Lstat(state.pairDir(oldID))
		return err != nil
	})
	if processGone(node) {
		t.Fatal("the node was restarted to settle")
	}
	if err := state.verifyPair(curID); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestWindowsUserAProgramIsHeldFromTheCheckThroughTheStartAndMustMatchItsName(t *testing.T) {
	state := windowsUserState(t)
	id := exePair(t, state, "held")
	program := filepath.Join(state.pairDir(id), userProgramName)
	started := false
	err := checkedStart(program, state.owner, id[:pairHalf], func() error {
		started = true
		if f, err := os.OpenFile(program, os.O_WRONLY, 0); err == nil {
			_ = f.Close()
			t.Error("the program could be opened for writing between the check and the start")
		}
		if err := os.Remove(program); err == nil {
			t.Error("the program could be deleted between the check and the start")
		}
		if err := os.Rename(program, program+".moved"); err == nil {
			t.Error("the program could be renamed between the check and the start")
		}
		return nil
	})
	if err != nil || !started {
		t.Fatalf("a matching program: %v, started %v", err, started)
	}
	started = false
	err = checkedStart(program, state.owner, strings.Repeat("0", pairHalf), func() error {
		started = true
		return nil
	})
	if !errors.Is(err, errPairHashes) || started {
		t.Fatalf("a program that is not the one named: %v, started %v", err, started)
	}
}

func TestWindowsKeeperHandoverStartsOnlyTheKeeperTheIdentityNames(t *testing.T) {
	i, _ := testInstaller(t)
	if err := i.install(); err != nil {
		t.Fatal(err)
	}
	id, err := i.state.readPointer()
	if err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(t.TempDir(), "started.txt")
	t.Setenv("TASKTO_TEST_KEEP_RECORD", record)
	keeper := filepath.Join(i.state.pairDir(id), userKeeperName)
	if err := launchProgram(keeper, i.state.owner, strings.Repeat("0", pairHalf)); !errors.Is(err, errPairHashes) {
		t.Fatalf("launch of a keeper that is not the one named: %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	if _, err := os.Stat(record); err == nil {
		t.Fatal("a keeper that is not the one named was started")
	}
	if err := launchProgram(keeper, i.state.owner, id[pairHalf+1:]); err != nil {
		t.Fatal(err)
	}
	eventuallyWithin(t, 20*time.Second, "the named keeper to start", func() bool {
		_, err := os.Stat(record)
		return err == nil
	})
}
