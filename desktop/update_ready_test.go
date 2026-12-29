package main

import (
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"taskto.ai/taskto/internal/lockfile"
	"taskto.ai/taskto/internal/nodes/update"
)

func readyTest(t *testing.T) *updaterTest {
	t.Helper()
	f := newUpdaterTest(t, "v1.0.0", "v1.1.0")
	f.window = true
	f.check(t.Context(), false)
	f.wants(t, updateReady, "v1.1.0", "")
	return f
}

func (f *updaterTest) nextStart() {
	f.keep(nil)
	f.begin(refusedUpdate{})
}

func (f *updaterTest) isKept(t *testing.T) {
	t.Helper()
	if f.folder.ready().From == "" {
		t.Error("the next start doesn't know of the update")
	}
}

func TestAReadyUpdateIsInstalledWhenThePersonQuits(t *testing.T) {
	f := readyTest(t)
	f.installWhenIdle()
	f.wants(t, updateWaiting, "v1.1.0", reasonWindow)
	f.installOnQuit()
	if len(f.handed) != 1 || f.released+f.opened != 0 {
		t.Fatalf("handed %d, released %d, opened %d", len(f.handed), f.released, f.opened)
	}
	j := f.handed[0]
	if !j.Quit || !j.AsStart || j.Window || j.Hidden || !j.needsClient() || j.Phase != phasePrepared || j.To != "v1.1.0" || j.SHA256 != f.from.rel.File.SHA256 {
		t.Errorf("%+v", j)
	}
	if f.installOnQuit(); len(f.handed) != 1 {
		t.Error("a second Quit installs it twice")
	}
}

func TestAReadyUpdateIsInstalledAtTheNextStart(t *testing.T) {
	f := readyTest(t)
	f.nextStart()
	if !f.installAtStart() || len(f.handed) != 1 {
		t.Fatalf("handed %d", len(f.handed))
	}
	j := f.handed[0]
	if j.Quit || !j.AsStart || !j.ClientRan || j.needsClient() || j.From != "v1.0.0" || j.To != "v1.1.0" || j.SHA256 != f.from.rel.File.SHA256 {
		t.Errorf("%+v", j)
	}
	f.nextStart()
	if f.installAtStart() {
		t.Error("the start after it installs it again")
	}
}

func TestWhatHoldsAReadyUpdateBackOnQuitAndAtTheNextStart(t *testing.T) {
	for name, set := range map[string]func(f *updaterTest, on bool){
		"work runs":                   func(f *updaterTest, on bool) { f.busy = on },
		"automatic updates are off":   func(f *updaterTest, on bool) { f.auto = !on },
		"the system ends the session": func(f *updaterTest, on bool) { f.ending = on },
	} {
		t.Run(name, func(t *testing.T) {
			f := readyTest(t)
			set(f, true)
			f.installOnQuit()
			f.isKept(t)
			f.nextStart()
			if f.installAtStart() || len(f.handed) != 0 {
				t.Fatal("it was installed")
			}
			f.isKept(t)
			set(f, false)
			if !f.installAtStart() {
				t.Fatal("it is not installed once nothing holds it back")
			}
		})
	}
}

func TestAStartInstallsOnlyWhatPassesEveryCheckAgain(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, f *updaterTest){
		"the signature":        func(t *testing.T, f *updaterTest) { f.from.readErr = codeError(t, update.CodeSignatureInvalid) },
		"the protocol":         func(t *testing.T, f *updaterTest) { f.from.readErr = codeError(t, update.CodeProtocol) },
		"an expired release":   func(t *testing.T, f *updaterTest) { f.from.readErr = codeError(t, update.CodeExpired) },
		"another app version":  func(_ *testing.T, f *updaterTest) { f.version = "v1.0.1" },
		"the same app version": func(t *testing.T, f *updaterTest) { offers(t, f, "v1.0.0") },
		"an older version":     func(t *testing.T, f *updaterTest) { offers(t, f, "v0.9.0") },
		"a major version":      func(t *testing.T, f *updaterTest) { offers(t, f, "v2.0.0") },
		"an app moved away":    func(_ *testing.T, f *updaterTest) { f.place.target = "/b/taskto.AppImage" },
		"a translocated app":   func(_ *testing.T, f *updaterTest) { f.place.problem = reasonTranslocated },
		"a folder of others":   func(_ *testing.T, f *updaterTest) { f.place.problem = reasonNotWritable },
		"a system package":     func(_ *testing.T, f *updaterTest) { f.place.kind = update.AppDeb },
		"no release source":    func(_ *testing.T, f *updaterTest) { f.source = nil },
		"another package": func(t *testing.T, f *updaterTest) {
			if err := os.WriteFile(f.folder.pack(update.AppImage), []byte("changed on the disk"), 0o700); err != nil {
				t.Fatal(err)
			}
		},
		"a refused version": func(t *testing.T, f *updaterTest) {
			if err := f.folder.refuse("v1.1.0", reasonNotHealthy); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := readyTest(t)
			f.nextStart()
			spoil(t, f)
			if f.installAtStart() || len(f.handed) != 0 {
				t.Fatal("it was installed")
			}
		})
	}
}

func offers(t *testing.T, f *updaterTest, version string) {
	t.Helper()
	left := f.folder.ready()
	left.Signed.Manifest = []byte(version)
	if err := f.folder.write(readyFile, left); err != nil {
		t.Fatal(err)
	}
}

func TestAnInstallationThatCantBeginLeavesTheAppUsable(t *testing.T) {
	f := readyTest(t)
	f.failHand = errors.New("no helper")
	f.installOnQuit()
	if len(f.handed) != 1 || f.released != 1 || f.opened != 1 {
		t.Fatalf("handed %d, released %d, opened %d", len(f.handed), f.released, f.opened)
	}
	f.isKept(t)
	f.nextStart()
	if f.installAtStart() {
		t.Fatal("the start ends with no helper to go on")
	}
	f.wants(t, updateFailed, "v1.1.0", reasonTool)
	f.nextStart()
	if f.installAtStart() || len(f.handed) != 2 {
		t.Fatal("every start tries it again")
	}
}

func TestQuitNeverWaitsForAnInstallationThatHangs(t *testing.T) {
	f := readyTest(t)
	hangs, asked := make(chan struct{}), make(chan struct{})
	defer close(hangs)
	f.rest = func() (func(), bool) { close(asked); <-hangs; return nil, false }
	d := &desktop{panel: &Panel{updates: f.updater}}
	quit := make(chan struct{})
	go d.quitsNow(time.Millisecond, func() { close(quit) })
	<-asked
	<-quit
}

func TestQuitInstallsBeforeTheAppEnds(t *testing.T) {
	f := readyTest(t)
	d := &desktop{panel: &Panel{updates: f.updater}}
	d.quitsNow(time.Hour, func() {
		if len(f.handed) != 1 {
			t.Error("the app ended before the update was handed over")
		}
		f.quits++
	})
	if f.quits != 1 {
		t.Fatalf("quit %d times", f.quits)
	}
}

func TestAStartWhileTheAppQuitsOpensItAgainOnceItHasEnded(t *testing.T) {
	const link = "taskto://pair?server=https%3A%2F%2Ftaskto.example&code=" + testCode
	for name, tc := range map[string]struct {
		starts [][]string
		want   []string
	}{
		"nobody starts it":       {nil, nil},
		"a start":                {[][]string{{"taskto-desktop"}}, []string{""}},
		"a start with a link":    {[][]string{{"taskto-desktop", link}}, []string{link}},
		"a link, then two more":  {[][]string{{"taskto-desktop", link}, {"taskto-desktop"}, nil}, []string{link}},
		"what no start may pass": {[][]string{{"taskto-desktop", "-taskto", "/tmp/other"}}, []string{""}},
	} {
		t.Run(name, func(t *testing.T) {
			f := readyTest(t)
			d := &desktop{panel: &Panel{updates: f.updater}, gate: &panelGate{}}
			var began []string
			app := d.options(t.TempDir(), fstest.MapFS{}, func() {}, func(link string) error { began = append(began, link); return nil })
			if d.late.takes([]string{"taskto-desktop"}) {
				t.Fatal("a start was kept while the app runs")
			}
			d.quitsNow(time.Hour, func() {
				for _, args := range tc.starts {
					app.SingleInstance.OnSecondInstanceLaunch(application.SecondInstanceData{Args: args})
				}
				if len(began) != 0 {
					t.Error("it started again before it ended")
				}
			})
			app.PostShutdown()
			app.PostShutdown()
			if !slices.Equal(began, tc.want) {
				t.Fatalf("it started again with %q, want %q", began, tc.want)
			}
		})
	}
}

func quitJournal(t *testing.T, phase updatePhase) (*helper, *fakePlatform, journal) {
	t.Helper()
	h, p, j := helperTest(t, phase)
	j = j.forAStart()
	j.Quit = true
	if err := h.folder.save(j); err != nil {
		t.Fatal(err)
	}
	return h, p, j
}

func (h *helper) finishes(t *testing.T) {
	t.Helper()
	if err := h.run(strings.NewReader(""), func() {}); err != nil {
		t.Fatal(err)
	}
}

func TestAfterAQuitTheAppStaysEndedAndItsNextStartProvesTheNewVersion(t *testing.T) {
	h, p, _ := quitJournal(t, phasePrepared)
	h.finishes(t)
	h.mustEnd(t, p, phaseInstalled, "", "replace", "left")
	h.finishes(t)
	h.mustEnd(t, p, phaseInstalled, "", "replace", "left")

	plan, j, _ := planStart(h.folder, "v1.1.0", false)
	if plan != startProve {
		t.Fatalf("plan %d", plan)
	}
	j.Quit = false
	if err := h.folder.save(j); err != nil {
		t.Fatal(err)
	}
	h.finishes(t)
	h.mustEnd(t, p, "", "", "replace", "left", "launch", "settle")
}

func TestAVersionInstalledOnQuitThatDoesNotStartGoesBackAndOpensTheEarlierOne(t *testing.T) {
	h, p, j := quitJournal(t, phaseInstalled)
	j.Quit = false
	if err := h.folder.save(j); err != nil {
		t.Fatal(err)
	}
	p.launched = func(journal) launched { return launched{ended: ended(), end: func() {}} }
	h.finishes(t)
	h.mustEnd(t, p, phaseRolledBack, reasonNotHealthy, "launch", "restore", "settle", "launch")
	plan, j, _ := planStart(h.folder, "v1.0.0", false)
	if outcome := settleStart(h.folder, j, p); plan != startNormally || outcome.Reason != reasonNotHealthy {
		t.Fatalf("plan %d, %+v", plan, outcome)
	}
	if h.folder.refused().Version != "v1.1.0" {
		t.Error("the broken version is tried again by itself")
	}
}

func TestAnInstallationThatFailsOnQuitOpensNothingAndTheNextStartSaysWhy(t *testing.T) {
	h, p, _ := quitJournal(t, phasePrepared)
	p.replaceErr = reasonFilesBusy
	h.finishes(t)
	h.mustEnd(t, p, phaseRolledBack, reasonFilesBusy, "replace", "restore", "settle")
	plan, j, _ := planStart(h.folder, "v1.0.0", false)
	if outcome := settleStart(h.folder, j, p); plan != startNormally || outcome != (refusedUpdate{"v1.1.0", reasonFilesBusy}) {
		t.Fatalf("plan %d, %+v", plan, outcome)
	}
}

func TestAStartDuringTheInstallationOnQuitOpensTheAppAfterIt(t *testing.T) {
	for name, c := range map[string]struct {
		fails error
		phase updatePhase
		did   []string
	}{
		"installed": {nil, "", []string{"replace", "left", "launch", "settle"}},
		"failed":    {reasonFilesBusy, phaseRolledBack, []string{"replace", "restore", "settle", "launch"}},
	} {
		t.Run(name, func(t *testing.T) {
			h, p, _ := quitJournal(t, phasePrepared)
			p.replaceErr = c.fails
			h.finishesAfter(t, func() {
				if plan, _, _ := planStart(h.folder, "v1.0.0", false); plan != startNothing {
					t.Errorf("plan %d while the app is replaced", plan)
				}
			})
			reason := updateReason("")
			if c.fails != nil {
				reason = reasonOf(c.fails, "")
			}
			h.mustEnd(t, p, c.phase, reason, c.did...)
		})
	}
}

func (h *helper) finishesAfter(t *testing.T, during func()) {
	t.Helper()
	app, alive := io.Pipe()
	done := make(chan error, 1)
	ready := make(chan struct{})
	go func() { done <- h.run(app, func() { close(ready) }) }()
	<-ready
	during()
	alive.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestAStartThatWaitedForTheHelperTakesOverFromIt(t *testing.T) {
	h, _, j := quitJournal(t, phaseInstalled)
	for _, c := range []struct {
		version      string
		link, waited bool
		plan         startPlan
	}{
		{"v1.1.0", false, false, startProve},
		{"v1.0.0", false, true, startProve},
		{"v1.1.0", true, false, startOnTrial},
		{"v1.1.0", true, true, startOnTrial},
		{"v1.0.0", false, false, startNormally},
	} {
		now := j
		if plan := planAlone(h.folder, &now, c.version, c.link, c.waited); plan != c.plan {
			t.Errorf("%+v: plan %d", c, plan)
		}
	}
}

func TestANewVersionThatNobodyWatchesIsTriedTwiceAtMost(t *testing.T) {
	h, _, j := quitJournal(t, phaseInstalled)
	j.Quit = false
	if err := h.folder.save(j); err != nil {
		t.Fatal(err)
	}
	for i, want := range []startPlan{startOnTrial, startOnTrial, startRestore} {
		plan, _, alone := planStart(h.folder, "v1.1.0", false)
		if alone != nil {
			alone.Close()
		}
		if plan != want {
			t.Fatalf("start %d: plan %d, want %d", i+1, plan, want)
		}
	}
}

func TestAnInstallationOnQuitThatTheSystemCutsOffIsTriedAgainLater(t *testing.T) {
	t.Run("before anything was replaced", func(t *testing.T) {
		h, p, _ := quitJournal(t, phasePrepared)
		if err := h.folder.write(readyFile, readyUpdate{From: "v1.0.0"}); err != nil {
			t.Fatal(err)
		}
		h.ends = func() bool { return true }
		h.finishes(t)
		h.mustEnd(t, p, phasePrepared, "")
		plan, j, _ := planStart(h.folder, "v1.0.0", false)
		if outcome := settleStart(h.folder, j, p); plan != startNormally || outcome.Version != "" {
			t.Fatalf("plan %d, %+v", plan, outcome)
		}
		if _, left := h.folder.load(); left || h.folder.ready().From != "v1.0.0" {
			t.Error("the start after it can't install the update")
		}
	})
	t.Run("while it was replaced", func(t *testing.T) {
		h, p, _ := quitJournal(t, phaseReplacing)
		if plan, _, _ := planStart(h.folder, "v1.0.0", false); plan != startRestore {
			t.Fatalf("plan %d", plan)
		}
		h.finishes(t)
		h.mustEnd(t, p, phaseRolledBack, reasonCutOff, "restore", "settle")
		_, j, _ := planStart(h.folder, "v1.0.0", false)
		if outcome := settleStart(h.folder, j, p); outcome.Reason != reasonCutOff {
			t.Fatalf("%+v", outcome)
		}
		if h.folder.refused().Version != "" {
			t.Error("a shutdown refused the version")
		}
	})
	t.Run("and the person's start puts it back and opens", func(t *testing.T) {
		h, p, j := quitJournal(t, phaseReplacing)
		j.Reason, j.Quit = j.cutOff(), false
		if err := h.folder.save(j); err != nil {
			t.Fatal(err)
		}
		h.finishes(t)
		h.mustEnd(t, p, phaseRolledBack, reasonCutOff, "restore", "settle", "launch")
	})
}

func TestAHelperThatCantStartNeverKeepsTheAppFromOpening(t *testing.T) {
	was, data := version, t.TempDir()
	t.Cleanup(func() { version = was })
	t.Setenv("LOCALAPPDATA", data)
	version = "v1.1.0"
	folder := updatesIn(data)
	if err := os.MkdirAll(string(folder), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := folder.save(journal{ID: "one", Phase: phaseInstalled, Quit: true, AsStart: true, From: "v1.0.0", To: version}); err != nil {
		t.Fatal(err)
	}
	on, _, goesOn := startAfterUpdate(data, place{kind: update.AppImage}, false)
	if !goesOn || on == nil || on.alone == nil {
		t.Fatalf("goes on %v, on trial %+v", goesOn, on)
	}
	on.alone.Close()
}

func TestAHandOverForgetsAnEarlierWishToOpenTheApp(t *testing.T) {
	folder := updateFolder(t.TempDir())
	if err := folder.want(); err != nil {
		t.Fatal(err)
	}
	if (&handOver{folder: folder}).start(journal{ID: "one"}) == nil {
		t.Fatal("the test's program is no helper")
	}
	if folder.wanted() {
		t.Error("the app would open by itself after a Quit")
	}
}

func TestThePersonsQuitInstallsAndTheSystemsDoesNot(t *testing.T) {
	var installs atomic.Int32
	quit := &ending{question: &oneQuestion{}, running: runningNothing, end: func(bool) { installs.Add(1) }}
	if !quit.allows(false) || installs.Load() != 0 {
		t.Fatal("a logout, a shutdown or a signal begins an installation")
	}
	if quit.allows(true) {
		t.Fatal("a person's Quit ended the app before the installation")
	}
	eventually(t, "the person's Quit installs", func() bool { return installs.Load() == 1 })
}

func TestTheComputerIsAtRestOnlyWhenTheNodeSaysSo(t *testing.T) {
	for says, want := range map[string]bool{
		`{"running":[]}`: true, `{"running":[{"kind":"job"}]}`: false, `{"running":[{"kind":"turn","name":"claude"}]}`: false, `{}`: false, ``: false,
	} {
		t.Setenv(fakeSeen, t.TempDir()+"/seen")
		t.Setenv(fakeSays, says)
		panel := testPanel(t, fakeClient(t, "client"))
		release, idle := panel.atRest()
		if idle != want {
			t.Errorf("%q: at rest %v", says, idle)
		}
		if idle {
			release()
		}
		if !panel.starting.TryLock() {
			t.Fatalf("%q: the client can't be started any more", says)
		}
	}
	t.Setenv(fakeSays, `{"running":[]}`)
	t.Setenv(fakeFail, "it can't be read")
	if _, idle := testPanel(t, fakeClient(t, "client")).atRest(); idle {
		t.Error("work that can't be read counts as none")
	}
}

func TestTheRunningClientsHoldDecidesOnQuit(t *testing.T) {
	for answer, want := range map[string]bool{"taskto-held 1 yes\n": true, "taskto-held 1 no\n": false} {
		client, _ := holdingClient(t, answer)
		if _, idle := testPanel(t, client).atRest(); idle != want {
			t.Errorf("%q: at rest %v", answer, idle)
		}
	}
}

func TestTheLockIsFreeAfterTheHelperLeftTheNewVersion(t *testing.T) {
	h, _, _ := quitJournal(t, phasePrepared)
	h.finishes(t)
	lock, err := lockfile.Lock(h.folder.lock())
	if err != nil {
		t.Fatal(err)
	}
	lock.Close()
}
