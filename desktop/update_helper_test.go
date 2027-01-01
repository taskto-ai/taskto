package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/lockfile"
	"taskto.ai/taskto/internal/nodes/update"
)

type fakePlatform struct {
	did        []string
	replaceErr error
	restoreErr error
	launched   func(j journal) launched
}

func (p *fakePlatform) replace(journal, updateFolder) error {
	p.did = append(p.did, "replace")
	return p.replaceErr
}

func (p *fakePlatform) restore(journal, updateFolder) error {
	p.did = append(p.did, "restore")
	return p.restoreErr
}

func (p *fakePlatform) launch(j journal, _ io.Writer) (launched, error) {
	p.did = append(p.did, "launch")
	return p.launched(j), nil
}

func (p *fakePlatform) left() { p.did = append(p.did, "left") }

func (p *fakePlatform) settled(journal, updateFolder) { p.did = append(p.did, "settle") }

func ended() <-chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}

func helperTest(t *testing.T, phase updatePhase) (*helper, *fakePlatform, journal) {
	t.Helper()
	folder := updateFolder(t.TempDir())
	if err := os.WriteFile(folder.pack(update.AppImage), []byte(packageBytes), 0o700); err != nil {
		t.Fatal(err)
	}
	j := journal{ID: "one", Phase: phase, Kind: update.AppImage, From: "v1.0.0", To: "v1.1.0", SHA256: releaseOf("v1.1.0").File.SHA256, ClientRan: true}
	if err := folder.save(j); err != nil {
		t.Fatal(err)
	}
	p := &fakePlatform{}
	p.launched = func(j journal) launched {
		if j.Phase == phaseReplaced {
			if err := folder.markHealthy(j.ID); err != nil {
				t.Error(err)
			}
		}
		return launched{ended: make(chan struct{}), end: func() { p.did = append(p.did, "end") }}
	}
	return &helper{folder: folder, platform: p, within: 5 * time.Second, output: io.Discard}, p, j
}

func (h *helper) mustEnd(t *testing.T, p *fakePlatform, phase updatePhase, reason updateReason, did ...string) {
	t.Helper()
	j, found := h.folder.load()
	if found != (phase != "") || j.Phase != phase || j.Reason != reason {
		t.Errorf("the journal says %+v, want %s %s", j, phase, reason)
	}
	if !slices.Equal(p.did, did) {
		t.Errorf("it did %q, want %q", p.did, did)
	}
}

func TestTheHelperReplacesOnlyAfterTheAppEnded(t *testing.T) {
	h, p, _ := helperTest(t, phasePrepared)
	app, alive := io.Pipe()
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() { done <- h.run(app, func() { close(ready) }) }()
	<-ready
	if held, err := lockfile.Lock(h.folder.lock()); err == nil {
		held.Close()
		t.Fatal("the helper holds no lock")
	}
	select {
	case err := <-done:
		t.Fatal("the helper did not wait for the app", err)
	case <-time.After(50 * time.Millisecond):
	}
	if len(p.did) != 0 {
		t.Fatalf("%q before the app ended", p.did)
	}
	alive.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	h.mustEnd(t, p, "", "", "replace", "launch", "settle")
	if _, err := os.Stat(h.folder.pack(update.AppImage)); err == nil {
		t.Error("the package was left behind")
	}
}

func TestAFailedUpdateReturnsToTheEarlierVersion(t *testing.T) {
	for name, c := range map[string]struct {
		change func(h *helper, p *fakePlatform)
		reason updateReason
		did    []string
	}{
		"another package": {func(h *helper, _ *fakePlatform) {
			_ = os.WriteFile(h.folder.pack(update.AppImage), []byte("changed on the disk"), 0o700)
		}, reasonDownload, []string{"restore", "settle", "launch"}},
		"half replaced": {func(_ *helper, p *fakePlatform) { p.replaceErr = errors.New("no room") }, reasonInstall, []string{"replace", "restore", "settle", "launch"}},
		"files in use":  {func(_ *helper, p *fakePlatform) { p.replaceErr = reasonFilesBusy }, reasonFilesBusy, []string{"replace", "restore", "settle", "launch"}},
		"it crashes": {func(_ *helper, p *fakePlatform) {
			p.launched = func(journal) launched {
				return launched{ended: ended(), end: func() { p.did = append(p.did, "end") }}
			}
		}, reasonNotHealthy, []string{"replace", "launch", "end", "restore", "settle", "launch"}},
		"it hangs": {func(h *helper, p *fakePlatform) {
			h.within = 10 * time.Millisecond
			p.launched = func(journal) launched {
				return launched{ended: make(chan struct{}), end: func() { p.did = append(p.did, "end") }}
			}
		}, reasonNotHealthy, []string{"replace", "launch", "end", "restore", "settle", "launch"}},
	} {
		t.Run(name, func(t *testing.T) {
			h, p, _ := helperTest(t, phasePrepared)
			c.change(h, p)
			if err := h.run(strings.NewReader(""), func() {}); err != nil {
				t.Fatal(err)
			}
			h.mustEnd(t, p, phaseRolledBack, c.reason, c.did...)
		})
	}
}

func TestAnInterruptedReplacementIsUndone(t *testing.T) {
	for _, phase := range []updatePhase{phaseReplacing, phaseReplaced} {
		h, p, _ := helperTest(t, phase)
		if err := h.run(strings.NewReader(""), func() {}); err != nil {
			t.Fatal(err)
		}
		h.mustEnd(t, p, phaseRolledBack, reasonInterrupted, "restore", "settle", "launch")
	}
}

func TestTheEarlierVersionStartsWhenTheJournalCantBeSaved(t *testing.T) {
	for _, phase := range []updatePhase{phasePrepared, phaseReplacing, phaseReplaced} {
		h, p, _ := helperTest(t, phase)
		if err := os.Mkdir(h.folder.path("journal.json.new"), 0o700); err != nil {
			t.Fatal(err)
		}
		plan := startNothing
		p.launched = func(journal) launched {
			plan, _, _ = planStart(h.folder, "v1.0.0", false)
			return launched{ended: ended(), end: func() {}}
		}
		if h.run(strings.NewReader(""), func() {}) == nil {
			t.Error("no error")
		}
		if plan != startNormally || !slices.Contains(p.did, "restore") {
			t.Errorf("%s: the earlier version's start is plan %d, after %q", phase, plan, p.did)
		}
	}
}

func TestADiskThatIsFullIsNotTheNewVersionsFault(t *testing.T) {
	h, p, _ := helperTest(t, phasePrepared)
	h.full = func() bool { return true }
	p.launched = func(journal) launched { return launched{ended: ended(), end: func() {}} }
	if err := h.run(strings.NewReader(""), func() {}); err != nil {
		t.Fatal(err)
	}
	if j, _ := h.folder.load(); j.Reason != reasonDisk {
		t.Fatalf("%+v", j)
	}
}

func TestTheHelperLetsGoBeforeItStartsTheEarlierVersion(t *testing.T) {
	h, p, _ := helperTest(t, phaseReplacing)
	free := false
	p.launched = func(journal) launched {
		if lock, err := lockfile.Lock(h.folder.lock()); err == nil {
			free = true
			_ = lock.Close()
		}
		return launched{ended: ended(), end: func() {}}
	}
	if err := h.run(strings.NewReader(""), func() {}); err != nil {
		t.Fatal(err)
	}
	if !free {
		t.Fatal("the earlier version starts while the helper holds the lock")
	}
}

func TestARestoreThatFailsIsNotTriedForever(t *testing.T) {
	h, p, _ := helperTest(t, phaseReplacing)
	p.restoreErr = errors.New("no room")
	if h.run(strings.NewReader(""), func() {}) == nil {
		t.Fatal("no error")
	}
	h.mustEnd(t, p, phaseStuck, reasonRestore, "restore", "launch")
	plan, j, _ := planStart(h.folder, "v1.0.0", false)
	if plan != startNormally {
		t.Fatalf("plan %d", plan)
	}
	if outcome := settleStart(h.folder, j, p); outcome != (refusedUpdate{"v1.1.0", reasonRestore}) {
		t.Fatalf("%+v", outcome)
	}
	if plan, _, _ := planStart(h.folder, "v1.0.0", false); plan != startNormally {
		t.Fatal("the next start tries again")
	}
}

func TestWhatTheNextStartDoesWithAnUnfinishedUpdate(t *testing.T) {
	for name, c := range map[string]struct {
		phase   updatePhase
		starts  int
		held    bool
		healthy bool
		version string
		plan    startPlan
		refused updateReason
	}{
		"never begun":               {phase: phasePrepared, version: "v1.0.0", plan: startNormally, refused: reasonInterrupted},
		"cut off while replacing":   {phase: phaseReplacing, version: "v1.0.0", plan: startRestore},
		"replaced, first start":     {phase: phaseReplaced, starts: 1, version: "v1.1.0", plan: startOnTrial},
		"replaced, start after two": {phase: phaseReplaced, starts: 2, version: "v1.1.0", plan: startRestore},
		"replaced and healthy":      {phase: phaseReplaced, starts: 1, healthy: true, version: "v1.1.0", plan: startNormally},
		"the earlier one is back":   {phase: phaseReplaced, starts: 1, version: "v1.0.0", plan: startNormally, refused: reasonInterrupted},
		"rolled back":               {phase: phaseRolledBack, version: "v1.0.0", plan: startNormally, refused: reasonNotHealthy},
		"rolled back, helper ends":  {phase: phaseRolledBack, held: true, version: "v1.0.0", plan: startNormally, refused: reasonNotHealthy},
		"being replaced":            {phase: phaseReplacing, held: true, version: "v1.0.0", plan: startNothing},
		"started by the helper":     {phase: phaseReplaced, starts: 1, held: true, version: "v1.1.0", plan: startOnTrial},
	} {
		t.Run(name, func(t *testing.T) {
			h, p, j := helperTest(t, c.phase)
			j.Starts = c.starts
			if c.phase == phaseRolledBack {
				j.Reason = reasonNotHealthy
			}
			if err := h.folder.save(j); err != nil {
				t.Fatal(err)
			}
			if c.healthy {
				if err := h.folder.markHealthy(j.ID); err != nil {
					t.Fatal(err)
				}
			}
			if c.held {
				lock, err := lockfile.Lock(h.folder.lock())
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Close()
			}
			plan, found, alone := planStart(h.folder, c.version, false)
			if plan != c.plan || (alone != nil) != (c.plan == startOnTrial && !c.held) {
				t.Fatalf("plan %d, want %d (alone %v)", plan, c.plan, alone != nil)
			}
			if alone != nil {
				defer alone.Close()
			}
			if plan == startNormally {
				if outcome := settleStart(h.folder, found, p); outcome.Reason != c.refused {
					t.Fatalf("%+v, want %q", outcome, c.refused)
				}
				if _, left := h.folder.load(); left {
					t.Fatal("the journal was left")
				}
			}
		})
	}
}

func TestANewVersionIsHealthyOnceItsPanelAndClientAnswer(t *testing.T) {
	folder := updateFolder(t.TempDir())
	answers := false
	panel, _ := says(t, "")
	if panel.Overview().Update.Restarted {
		t.Fatal("a normal launch was marked as an update")
	}
	on := &trial{folder: folder, journal: journal{ID: "one", ClientRan: true}, answers: func() bool { return answers }}
	panel.trial = on
	steps := []func(){on.panelShown, func() { on.beginDone(nil) }, on.heard}
	for i, step := range steps {
		step()
		if folder.isHealthy("one") || !on.waits() || panel.Overview().Update.Restarted {
			t.Fatalf("healthy after step %d with no answer from the client", i)
		}
	}
	answers = true
	on.heard()
	if !folder.isHealthy("one") || folder.isHealthy("two") || on.waits() || !panel.Overview().Update.Restarted {
		t.Fatal("not healthy, or healthy for another update")
	}
	refused := &trial{folder: updateFolder(t.TempDir()), journal: journal{ID: "one", ClientRan: true}, answers: func() bool { return true }}
	refused.panelShown()
	refused.beginDone(errClient)
	if refused.folder.isHealthy("one") {
		t.Fatal("healthy with a client that did not start")
	}
	idle := &trial{folder: updateFolder(t.TempDir()), journal: journal{ID: "one"}, answers: func() bool { return false }}
	idle.beginDone(nil)
	if idle.folder.isHealthy("one") {
		t.Fatal("healthy with a blank panel")
	}
	idle.panelShown()
	if !idle.folder.isHealthy("one") {
		t.Fatal("a computer whose client did not run is never healthy")
	}
	unsafe := &trial{folder: updateFolder(t.TempDir()), journal: journal{ID: "one", ClientRan: true, Refused: true}, answers: func() bool { return false }}
	unsafe.panelShown()
	unsafe.beginDone(errClient)
	if !unsafe.folder.isHealthy("one") {
		t.Fatal("the version is blamed for an account that the node refused before the update")
	}
	var none *trial
	none.panelShown()
	none.beginDone(nil)
	none.heard()
	none.quits()
	if none.waits() {
		t.Fatal("an ordinary start waits")
	}
}

func TestATrialAloneFinishesTheUpdateItself(t *testing.T) {
	h, p, _ := helperTest(t, phaseReplaced)
	plan, j, lock := planStart(h.folder, "v1.1.0", false)
	if plan != startOnTrial || lock == nil || j.Starts != 1 {
		t.Fatalf("%d %+v", plan, j)
	}
	j.ClientRan = false
	on := &trial{folder: h.folder, journal: j, alone: lock, platform: p, answers: func() bool { return true }}
	on.panelShown()
	on.beginDone(nil)
	if _, left := h.folder.load(); left || !slices.Equal(p.did, []string{"settle"}) {
		t.Fatalf("journal left %v, did %q", left, p.did)
	}
	free, err := lockfile.Lock(h.folder.lock())
	if err != nil {
		t.Fatal("the lock was kept")
	}
	free.Close()
}

func TestAFileIsPutInPlaceWhole(t *testing.T) {
	dir := t.TempDir()
	from, target := filepath.Join(dir, "from"), filepath.Join(dir, "target")
	for path, text := range map[string]string{from: "new", target: "old"} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := putInPlace(from, target, 0o700); err != nil {
		t.Fatal(err)
	}
	if same, err := sameFile(from, target); err != nil || !same {
		t.Fatal(same, err)
	}
	if err := putInPlace(filepath.Join(dir, "missing"), target, 0o700); err == nil {
		t.Fatal("no error")
	}
	if data, _ := os.ReadFile(target); string(data) != "new" {
		t.Fatalf("a failed replacement changed the target to %q", data)
	}
	if left, _ := os.ReadDir(dir); len(left) != 2 {
		t.Fatalf("%d files left", len(left))
	}
}

func TestAFileThatCantTakeItsPlaceLeavesTheOldOne(t *testing.T) {
	failed, unwritten := errors.New("held"), errors.New("no room")
	for name, c := range map[string]struct{ written, want error }{
		"the rename fails": {nil, failed},
		"the write failed": {unwritten, unwritten},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			temp, target := filepath.Join(dir, "target.new"), filepath.Join(dir, "target")
			for path, text := range map[string]string{temp: "new", target: "old"} {
				if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			renamed := false
			err := takePlace(temp, target, c.written, func(string, string) error {
				renamed = true
				return failed
			})
			if !errors.Is(err, c.want) || renamed != (c.written == nil) {
				t.Errorf("%v, renamed %v", err, renamed)
			}
			if data, err := os.ReadFile(target); err != nil || string(data) != "old" {
				t.Errorf("the old file is %q, %v", data, err)
			}
			if _, err := os.Stat(temp); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the new file was left: %v", err)
			}
		})
	}
}
