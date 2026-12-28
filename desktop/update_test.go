package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"taskto.ai/taskto/internal/nodeactivity"
	"taskto.ai/taskto/internal/nodes/update"
)

var quickPace = pace{first: time.Millisecond, every: time.Hour, again: time.Hour, idle: time.Millisecond}

const packageBytes = "the new package"

func releaseOf(version string) update.Release {
	sum := sha256.Sum256([]byte(packageBytes))
	return update.Release{Version: version, File: update.File{Name: "x_" + version + ".deb", Size: int64(len(packageBytes)), SHA256: hex.EncodeToString(sum[:])}, Signed: true}
}

type fakeSource struct {
	rel      update.Release
	err      error
	fetchErr error
	readErr  error
	fetched  int
}

func (s *fakeSource) LatestApp(context.Context, update.AppKind) (update.Release, update.SignedApp, error) {
	return s.rel, update.SignedApp{Manifest: []byte(s.rel.Version)}, s.err
}

func (s *fakeSource) ReadApp(signed update.SignedApp, _ update.AppKind) (update.Release, error) {
	if s.readErr != nil {
		return update.Release{}, s.readErr
	}
	return releaseOf(string(signed.Manifest)), nil
}

func (s *fakeSource) FetchFile(_ context.Context, _ update.Release, root *os.Root, name string) error {
	s.fetched++
	if s.fetchErr != nil {
		return s.fetchErr
	}
	return root.WriteFile(name, []byte(packageBytes), 0o700)
}

type updaterTest struct {
	*updater
	from     *fakeSource
	auto     bool
	window   bool
	busy     bool
	ending   bool
	unsafe   bool
	agreed   bool
	why      updateReason
	prepared error
	handed   []journal
	failHand error
	released int
	opened   int
	late     func()
	quits    int
}

func newUpdaterTest(t *testing.T, running, offered string) *updaterTest {
	t.Helper()
	f := &updaterTest{from: &fakeSource{rel: releaseOf(offered)}, auto: true}
	f.updater = &updater{
		version: running, place: place{kind: update.AppImage, target: "/a/taskto.AppImage"}, source: f.from, folder: updateFolder(filepath.Join(t.TempDir(), "updates")),
		auto:    func() bool { return f.auto },
		facts:   func() (bool, bool, bool) { return true, true, f.window },
		refuses: func() bool { return f.unsafe },
		quiet: func() (func(), bool) {
			if f.busy {
				return nil, false
			}
			if f.late != nil {
				f.late()
			}
			return func() { f.released++ }, true
		},
		shut: func(evenOpen bool) (func(), bool) {
			if f.window && !evenOpen {
				return nil, false
			}
			return func() { f.opened++ }, true
		},
		agrees:  func() (bool, updateReason) { return f.agreed, f.why },
		prepare: func(context.Context, journal, updateFolder) error { return f.prepared },
		handOff: func(j journal) error { f.handed = append(f.handed, j); return f.failHand },
		quit:    func() { f.quits++ }, changed: func() {},
	}
	f.rest, f.ends = f.quiet, func() bool { return f.ending }
	f.begin(refusedUpdate{})
	return f
}

func (f *updaterTest) wants(t *testing.T, state updateState, available string, reason updateReason) {
	t.Helper()
	if view := f.look(); view.State != state || view.Available != available || view.Reason != reason {
		t.Fatalf("%+v, want %s %q %q", view, state, available, reason)
	}
}

func codeError(t *testing.T, code update.Code) error {
	t.Helper()
	err := error(&update.Error{Code: code})
	if update.CodeOf(err) != code {
		t.Fatal("the update package's errors carry no code")
	}
	return err
}

func TestACheckEndsInTheStateItsAnswerMeans(t *testing.T) {
	for _, c := range []struct {
		running, offered string
		err              error
		state            updateState
		available        string
		reason           updateReason
	}{
		{"v1.2.0", "v1.3.0", nil, updateReady, "v1.3.0", ""},
		{"v1.2.0", "v1.2.0", nil, updateCurrent, "", ""},
		{"v1.2.0", "v1.1.9", nil, updateCurrent, "", ""},
		{"v1.2.0", "v2.0.0", nil, updateManual, "v2.0.0", reasonMajor},
		{"0.0.0-preview.7.g0123456789ab", "v0.2.0", nil, updateReady, "v0.2.0", ""},
		{"v1.2.0", "", codeError(t, update.CodeNoPackages), updateNone, "", ""},
		{"v1.2.0", "", codeError(t, update.CodeUnreachable), updateFailed, "", reasonUnreachable},
		{"v1.2.0", "", codeError(t, update.CodeSignatureInvalid), updateFailed, "", reasonSignature},
		{"v1.2.0", "", codeError(t, update.CodeProduct), updateFailed, "", reasonManifest},
		{"v1.2.0", "", codeError(t, update.CodeExpired), updateFailed, "", reasonExpired},
		{"v1.2.0", "", codeError(t, update.CodeProtocol), updateManual, "", reasonProtocol},
	} {
		f := newUpdaterTest(t, c.running, c.offered)
		f.from.err = c.err
		f.check(t.Context(), false)
		f.wants(t, c.state, c.available, c.reason)
		if c.state != updateReady && f.from.fetched != 0 {
			t.Errorf("%s was downloaded", c.offered)
		}
		if f.installWhenIdle(); (len(f.handed) > 0) != (c.state == updateReady) {
			t.Errorf("%s to %s: handed over %d times", c.running, c.offered, len(f.handed))
		}
	}
}

func TestADownloadThatDoesNotMatchIsNeverInstalled(t *testing.T) {
	for _, c := range []struct {
		fetch, prepare error
		reason         updateReason
	}{
		{codeError(t, update.CodeHashMismatch), nil, reasonDownload},
		{codeError(t, update.CodeSizeMismatch), nil, reasonDownload},
		{codeError(t, update.CodeUnreachable), nil, reasonUnreachable},
		{io.ErrShortWrite, nil, reasonDisk},
		{nil, reasonPackage, reasonPackage},
		{nil, errors.New("something nobody foresaw"), reasonTool},
	} {
		f := newUpdaterTest(t, "v1.0.0", "v1.1.0")
		f.from.fetchErr, f.prepared = c.fetch, c.prepare
		f.check(t.Context(), false)
		f.wants(t, updateFailed, "v1.1.0", c.reason)
		f.installWhenIdle()
		f.installNow()
		if len(f.handed) != 0 {
			t.Errorf("%s: it was installed", c.reason)
		}
	}
}

func TestAVerifiedDownloadIsNotTakenAgain(t *testing.T) {
	f := newUpdaterTest(t, "v1.0.0", "v1.1.0")
	f.window = true
	f.check(t.Context(), false)
	f.installWhenIdle()
	f.check(t.Context(), false)
	if f.from.fetched != 1 {
		t.Errorf("downloaded %d times", f.from.fetched)
	}
	f.from.err = codeError(t, update.CodeUnreachable)
	f.check(t.Context(), false)
	f.wants(t, updateReady, "v1.1.0", "")
}

func TestAnUpdateWaitsForWorkAndForTheWindow(t *testing.T) {
	f := newUpdaterTest(t, "v1.0.0", "v1.1.0")
	f.window, f.busy = true, true
	f.check(t.Context(), false)
	f.installWhenIdle()
	f.wants(t, updateWaiting, "v1.1.0", reasonWindow)
	f.window = false
	f.installWhenIdle()
	f.wants(t, updateWaiting, "v1.1.0", reasonWork)
	if len(f.handed)+f.quits != 0 {
		t.Fatal("a busy computer was updated")
	}
	f.busy = false
	f.installWhenIdle()
	f.wants(t, updateInstalling, "v1.1.0", "")
	if len(f.handed) != 1 || f.quits != 1 || f.released != 0 {
		t.Fatalf("handed %d, quit %d, released %d", len(f.handed), f.quits, f.released)
	}
	j := f.handed[0]
	if j.Phase != phasePrepared || j.From != "v1.0.0" || j.To != "v1.1.0" || !j.ClientRan || !j.Hidden || j.Window || j.SHA256 != f.from.rel.File.SHA256 {
		t.Errorf("%+v", j)
	}
}

func TestAnUpdateByItselfNeverRestartsANodeThatMayNotStartAgain(t *testing.T) {
	f := newUpdaterTest(t, "v1.0.0", "v1.1.0")
	f.check(t.Context(), false)
	f.late = func() { f.unsafe = true }
	f.installWhenIdle()
	f.wants(t, updateWaiting, "v1.1.0", reasonRefuses)
	if len(f.handed)+f.quits != 0 || f.released != 1 {
		t.Fatalf("handed %d, quit %d, released %d", len(f.handed), f.quits, f.released)
	}
	f.late, f.unsafe = nil, false
	f.installWhenIdle()
	if len(f.handed) != 1 || f.handed[0].Refused {
		t.Fatalf("once the account is ordinary again: %+v", f.handed)
	}
}

func TestAPersonsRestartUpdatesANodeThatRefusesWork(t *testing.T) {
	f := newUpdaterTest(t, "v1.0.0", "v1.1.0")
	f.unsafe = true
	f.check(t.Context(), false)
	f.installNow()
	if len(f.handed) != 1 || f.quits != 1 || !f.handed[0].ClientRan || !f.handed[0].Refused {
		t.Fatalf("handed %+v, quit %d", f.handed, f.quits)
	}
}

func TestWhatChangedWhileTheNodeWasHeldStopsTheUpdate(t *testing.T) {
	for name, c := range map[string]struct {
		change func(f *updaterTest)
		reason updateReason
		opened int
	}{
		"the window was opened": {func(f *updaterTest) { f.window = true }, reasonWindow, 0},
		"the switch was set":    {func(f *updaterTest) { f.auto = false }, "", 1},
	} {
		t.Run(name, func(t *testing.T) {
			f := newUpdaterTest(t, "v1.0.0", "v1.1.0")
			f.check(t.Context(), false)
			f.late = func() { c.change(f) }
			f.installWhenIdle()
			if len(f.handed)+f.quits != 0 || f.released != 1 || f.opened != c.opened {
				t.Fatalf("handed %d, quit %d, released %d, opened %d", len(f.handed), f.quits, f.released, f.opened)
			}
			if view := f.look(); view.Reason != c.reason || view.State == updateInstalling {
				t.Errorf("%+v", view)
			}
			f.late = nil
			if f.installNow(); len(f.handed) != 1 || f.quits != 1 {
				t.Errorf("the person's restart was stopped: handed %d, quit %d", len(f.handed), f.quits)
			}
		})
	}
}

func TestTheWindowStaysShutDuringAnUpdate(t *testing.T) {
	t.Setenv(fakeMode, "window")
	t.Setenv(fakeSeen, filepath.Join(t.TempDir(), "seen"))
	window := &tasktoWindow{program: os.Args[0], output: io.Discard}
	t.Cleanup(window.close)
	open, shut := window.keepShut(false)
	if !shut || !errors.Is(window.open("https://a.example"), errUpdating) || window.isOpen() {
		t.Fatal("the window opened during an update")
	}
	open()
	if err := window.open("https://a.example"); err != nil {
		t.Fatal(err)
	}
	if _, shut := window.keepShut(false); shut {
		t.Fatal("an open window doesn't stop the update")
	}
	if _, shut := window.keepShut(true); !shut {
		t.Fatal("an open window stops the person's restart")
	}
}

func TestAVersionThatKeepsFailingIsTakenLessOftenAndThenRefused(t *testing.T) {
	for _, c := range []struct {
		fetch, prepare error
		refused        bool
	}{
		{codeError(t, update.CodeHashMismatch), nil, true},
		{nil, reasonPackage, true},
		{nil, reasonTool, false},
		{codeError(t, update.CodeUnreachable), nil, false},
		{syscall.ENOSPC, nil, false},
		{nil, &os.PathError{Op: "write", Err: syscall.ENOSPC}, false},
	} {
		f := newUpdaterTest(t, "v1.0.0", "v1.1.0")
		f.pace = pace{every: 24 * time.Hour, again: time.Hour}
		f.from.fetchErr, f.prepared = c.fetch, c.prepare
		for i, want := range []time.Duration{time.Hour, 2 * time.Hour, 4 * time.Hour} {
			if got := f.check(t.Context(), false); got != want {
				t.Errorf("after failure %d the next look is in %s, want %s", i+1, got, want)
			}
			f.begin(refusedUpdate{})
			before := f.from.fetched
			if f.check(t.Context(), false); f.from.fetched != before || f.behind.Tries != i+1 {
				t.Fatalf("tried again after failure %d, before its time", i+1)
			}
			f.behind.Again = time.Now()
		}
		f.check(t.Context(), false)
		if tried := f.behind.Tries > 3; tried == c.refused {
			t.Errorf("%v %v: downloaded %d times", c.fetch, c.prepare, f.from.fetched)
		}
		f.from.fetchErr, f.prepared = nil, nil
		if f.check(t.Context(), true); f.look().State != updateReady {
			t.Errorf("the person's check was refused: %+v", f.look())
		}
	}
}

func TestQuittingDuringADownloadIsNoFailure(t *testing.T) {
	f := newUpdaterTest(t, "v1.0.0", "v1.1.0")
	ctx, quit := context.WithCancel(t.Context())
	f.prepare = func(context.Context, journal, updateFolder) error {
		quit()
		return errors.New("the check was cut off")
	}
	f.check(ctx, false)
	if found := f.folder.setback(); f.behind.Tries != 0 || found.Tries != 0 {
		t.Fatalf("counted against the version: %+v", found)
	}
}

func TestAnInstallationThatFailedForNowIsTriedAgainLater(t *testing.T) {
	for reason, c := range map[updateReason]struct{ tries, refusedAfter int }{
		reasonDisk: {5, 0}, reasonTool: {5, 0}, reasonFilesBusy: {5, 0}, reasonInstall: {4, 3}, reasonNotHealthy: {1, 1}, reasonInterrupted: {1, 1},
	} {
		f := newUpdaterTest(t, "v1.0.0", "v1.1.0")
		f.pace = pace{every: 24 * time.Hour, again: time.Hour}
		if err := os.MkdirAll(string(f.folder), 0o700); err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= c.tries; i++ {
			j := journal{ID: "one", Phase: phaseRolledBack, To: "v1.1.0", Reason: reason}
			f.begin(settleStart(f.folder, j, &fakePlatform{}))
			f.wants(t, updateFailed, "v1.1.0", reason)
			if f.check(t.Context(), false); f.look().State != updateFailed {
				t.Fatalf("%s: taken again at once after failure %d", reason, i)
			}
			f.behind.Again = time.Now()
			f.check(t.Context(), false)
			if refused := f.look().State != updateReady; refused != (c.refusedAfter > 0 && i >= c.refusedAfter) {
				t.Fatalf("%s: refused %v after failure %d", reason, refused, i)
			}
		}
	}
}

func TestAHandOverThatFailsIsTriedAgainLater(t *testing.T) {
	f := newUpdaterTest(t, "v1.0.0", "v1.1.0")
	f.pace = pace{first: time.Hour, every: time.Hour, again: 20 * time.Millisecond, idle: time.Millisecond}
	f.failHand = &os.PathError{Op: "write", Err: syscall.ENOSPC}
	f.check(t.Context(), false)
	f.installWhenIdle()
	f.wants(t, updateFailed, "v1.1.0", reasonDisk)
	if f.folder.refused().Version != "" {
		t.Fatal("a full disk refused the version")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	if f.follow(ctx); len(f.handed) < 2 {
		t.Fatal("it was not tried again after its wait")
	}
}

func TestAClockSetBackDoesNotStopTheRetries(t *testing.T) {
	f := newUpdaterTest(t, "v1.0.0", "v1.1.0")
	f.pace = pace{every: 24 * time.Hour, again: time.Hour}
	f.behind = setback{Version: "v1.1.0", Reason: reasonDisk, Tries: 1, Again: time.Now().Add(25 * time.Hour)}
	f.check(t.Context(), false)
	f.wants(t, updateReady, "v1.1.0", "")
}

func TestAPackageThatWasNotAtFaultIsNotDownloadedAgain(t *testing.T) {
	f := newUpdaterTest(t, "v1.0.0", "v1.1.0")
	f.prepared = reasonTool
	f.check(t.Context(), false)
	f.prepared, f.behind.Again = nil, time.Now()
	if f.check(t.Context(), false); f.from.fetched != 1 || f.look().State != updateReady {
		t.Fatalf("downloaded %d times, %+v", f.from.fetched, f.look())
	}
}

func TestAProgramThatFailedIsToldFromABadPackage(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ran := func(path string) error {
		started, err := startChild(io.Discard, io.Discard, path, "-no-such-flag")
		if err != nil {
			return err
		}
		<-started.done
		return started.err
	}
	garbage := filepath.Join(t.TempDir(), "garbage.exe")
	if err := os.WriteFile(garbage, []byte("no program"), 0o700); err != nil {
		t.Fatal(err)
	}
	over, cancel := context.WithCancel(t.Context())
	cancel()
	for name, c := range map[string]struct {
		ctx  context.Context
		err  error
		want updateReason
	}{
		"nothing failed":      {t.Context(), nil, ""},
		"it ended with 1":     {t.Context(), ran(self), reasonPackage},
		"it isn't there":      {t.Context(), ran(filepath.Join(t.TempDir(), "none")), reasonPackage},
		"it is no program":    {t.Context(), ran(garbage), reasonPackage},
		"exec finds nothing":  {t.Context(), exec.ErrNotFound, reasonPackage},
		"it took too long":    {over, ran(self), reasonTool},
		"it could not be run": {t.Context(), syscall.EAGAIN, reasonTool},
	} {
		if got := programFailure(c.ctx, c.err); got != c.want {
			t.Errorf("%s: %q for %v", name, got, c.err)
		}
	}
}

func TestQuittingWaitsForThePreparationButNotForLong(t *testing.T) {
	d := &desktop{taskto: &tasktoWindow{}, client: newLocalClient("none", func() {})}
	cleaned := false
	d.updating.Go(func() {
		time.Sleep(100 * time.Millisecond)
		cleaned = true
	})
	if d.shutdown(); !cleaned {
		t.Fatal("the app ended before the image was detached")
	}
	stuck := make(chan struct{})
	defer close(stuck)
	d.updating.Go(func() { <-stuck })
	begun := time.Now()
	if waitAtMost(&d.updating, 50*time.Millisecond); time.Since(begun) > 2*time.Second {
		t.Fatal("a preparation that hangs holds up the end")
	}
}

func TestAFullDiskIsNotTheReleasesFault(t *testing.T) {
	f := newUpdaterTest(t, "v1.0.0", "v1.1.0")
	f.prepared = &os.PathError{Op: "write", Err: syscall.ENOSPC}
	f.check(t.Context(), false)
	f.wants(t, updateFailed, "v1.1.0", reasonDisk)
}

func TestAReleaseThatCantBeReadIsAskedForLessOften(t *testing.T) {
	f := newUpdaterTest(t, "v1.0.0", "v1.0.0")
	f.pace = pace{every: 24 * time.Hour, again: time.Hour}
	f.from.err = codeError(t, update.CodeUnreachable)
	for i, want := range []time.Duration{1, 2, 4, 8, 16, 24, 24} {
		if got := f.check(t.Context(), false); got != want*time.Hour {
			t.Errorf("look %d: %s", i, got)
		}
	}
	f.from.err = nil
	f.check(t.Context(), false)
	f.from.err = codeError(t, update.CodeUnreachable)
	if got := f.check(t.Context(), false); got != time.Hour {
		t.Errorf("an answer doesn't end the wait: %s", got)
	}
}

func TestSettingsThatCantBeReadTurnUpdatesOff(t *testing.T) {
	panel := testPanel(t, newLocalClient("none", func() {}))
	if s := panel.settings.load(); s.ManualUpdates || s.unread {
		t.Fatalf("a new computer: %+v", s)
	}
	if err := panel.SetServer("https://a.example"); err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{"", `{"server":"https://a.exa`, "null x"} {
		if err := os.WriteFile(panel.settings.path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if s := panel.settings.load(); !s.ManualUpdates {
			t.Errorf("%q turned automatic updates on", content)
		}
		if !panel.Overview().Update.Unread {
			t.Errorf("%q: the panel doesn't say it", content)
		}
	}
	if err := panel.SetServer("https://a.example"); err != nil {
		t.Fatal(err)
	}
	if s := panel.settings.load(); !s.ManualUpdates || s.unread {
		t.Fatalf("saving the server turned automatic updates on: %+v", s)
	}
}

func TestSettingsAreSavedWhole(t *testing.T) {
	file := settingsFile{filepath.Join(t.TempDir(), "settings.json")}
	if err := file.save(settings{Server: "https://a.example", ManualUpdates: true}); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(file.path+".new", 0o700); err != nil {
		t.Fatal(err)
	}
	if file.save(settings{}) == nil {
		t.Fatal("the file was written in place")
	}
	if s := file.load(); s.Server != "https://a.example" || !s.ManualUpdates {
		t.Fatalf("a failed save changed the file: %+v", s)
	}
}

func TestThePersonMayUpdateWhileWorkRuns(t *testing.T) {
	f := newUpdaterTest(t, "v1.0.0", "v1.1.0")
	f.busy, f.window = true, true
	f.check(t.Context(), true)
	f.why = reasonJobs
	f.installNow()
	f.wants(t, updateWaiting, "v1.1.0", reasonJobs)
	f.why = ""
	f.installNow()
	if len(f.handed) != 0 {
		t.Fatal("the answer No was ignored")
	}
	f.agreed = true
	f.installNow()
	if len(f.handed) != 1 || f.quits != 1 || !f.handed[0].Window {
		t.Fatalf("%+v, quit %d", f.handed, f.quits)
	}
}

func TestUnreadableWorkCountsAsBusy(t *testing.T) {
	ask := func() bool { t.Error("the question names no work"); return true }
	for reason, running := range map[updateReason]*nodeactivity.Report{reasonWork: nil, reasonTransfer: {}} {
		if agreed, why := agreesToUpdate(running, ask); agreed || why != reason {
			t.Errorf("%+v: %v %q", running, agreed, why)
		}
	}
	if agreed, _ := agreesToUpdate(runningNow(1, 0), func() bool { return true }); !agreed {
		t.Error("the person's yes was ignored")
	}
}

func TestWithoutTheSwitchNothingHappensByItself(t *testing.T) {
	f := newUpdaterTest(t, "v1.0.0", "v1.1.0")
	f.auto, f.pace = false, quickPace
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	f.follow(ctx)
	f.wants(t, updateUnchecked, "", "")
	f.check(t.Context(), true)
	f.installWhenIdle()
	f.wants(t, updateReady, "v1.1.0", "")
	if len(f.handed) != 0 {
		t.Error("it was installed")
	}
}

func TestTheUpdaterChecksAndInstallsByItself(t *testing.T) {
	f := newUpdaterTest(t, "v1.0.0", "v1.1.0")
	f.pace = quickPace
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	f.follow(ctx)
	if len(f.handed) != 1 || f.quits != 1 {
		t.Fatalf("handed over %d times, quit %d times", len(f.handed), f.quits)
	}
}

func TestADebIsOnlyExplained(t *testing.T) {
	f := newUpdaterTest(t, "v1.0.0", "v1.1.0")
	f.place = place{kind: update.AppDeb, target: "/usr/lib/taskto-desktop/taskto-desktop"}
	f.check(t.Context(), true)
	f.wants(t, updateManual, "v1.1.0", reasonDeb)
	f.installWhenIdle()
	f.installNow()
	if f.from.fetched+len(f.handed)+f.quits != 0 {
		t.Fatal("the app acted on a .deb")
	}
	command := f.look().Command
	for _, part := range []string{"/download/v1.1.0/x_v1.1.0.deb", f.from.rel.File.SHA256 + "  x_v1.1.0.deb", "sha256sum -c", "sudo apt install ./x_v1.1.0.deb"} {
		if !strings.Contains(command, part) {
			t.Errorf("%q lacks %q", command, part)
		}
	}
}

func TestAPlaceThatCantBeReplacedSaysWhy(t *testing.T) {
	for _, problem := range []updateReason{reasonTranslocated, reasonDiskImage, reasonNotWritable} {
		f := newUpdaterTest(t, "v1.0.0", "v1.1.0")
		f.place.problem = problem
		f.check(t.Context(), true)
		f.wants(t, updateFailed, "v1.1.0", problem)
		if f.installNow(); f.from.fetched+len(f.handed) != 0 {
			t.Error("it was downloaded or installed")
		}
	}
}

func TestADevelopmentBuildNeverAsks(t *testing.T) {
	f := newUpdaterTest(t, "dev", "v1.1.0")
	f.source = nil
	f.pace = quickPace
	f.begin(refusedUpdate{})
	f.follow(t.Context())
	f.wants(t, updateUnsupported, "", "")
	var none *updater
	if none.look().State != updateUnsupported {
		t.Error("a panel with no updater offers updates")
	}
}

func TestARefusedVersionWaitsForThePerson(t *testing.T) {
	f := newUpdaterTest(t, "v1.0.0", "v1.1.0")
	if err := os.MkdirAll(string(f.folder), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := f.folder.refuse("v1.1.0", reasonNotHealthy); err != nil {
		t.Fatal(err)
	}
	f.check(t.Context(), false)
	f.wants(t, updateFailed, "v1.1.0", reasonNotHealthy)
	f.installWhenIdle()
	if f.from.fetched+len(f.handed) != 0 {
		t.Fatal("a version that failed was tried again by itself")
	}
	f.from.rel = releaseOf("v1.1.1")
	f.check(t.Context(), false)
	f.wants(t, updateReady, "v1.1.1", "")
	f.from.rel = releaseOf("v1.1.0")
	f.check(t.Context(), true)
	f.wants(t, updateReady, "v1.1.0", "")
}

func TestAHelperThatDoesNotStartLeavesTheAppRunning(t *testing.T) {
	f := newUpdaterTest(t, "v1.0.0", "v1.1.0")
	f.failHand = errors.New("no helper")
	f.check(t.Context(), false)
	f.installWhenIdle()
	f.wants(t, updateFailed, "v1.1.0", reasonTool)
	f.installWhenIdle()
	if f.quits != 0 || f.released != 1 || f.opened != 1 || len(f.handed) != 1 {
		t.Fatalf("quit %d, released %d, handed %d", f.quits, f.released, len(f.handed))
	}
}

func TestTheSwitchAndTheServerAreSavedTogether(t *testing.T) {
	panel := testPanel(t, newLocalClient("none", func() {}))
	if err := panel.SetAutoUpdates(false); err != nil {
		t.Fatal(err)
	}
	if err := panel.SetServer("https://a.example"); err != nil {
		t.Fatal(err)
	}
	if s := panel.settings.load(); !s.ManualUpdates || s.Server != "https://a.example" {
		t.Fatalf("%+v", s)
	}
	if err := panel.SetAutoUpdates(true); err != nil {
		t.Fatal(err)
	}
	if s := panel.settings.load(); s.ManualUpdates || s.Server != "https://a.example" {
		t.Fatalf("%+v", s)
	}
}

func holdingClient(t *testing.T, answer string) (*localClient, func() []string) {
	t.Helper()
	seen := filepath.Join(t.TempDir(), "seen")
	t.Setenv(fakeSeen, seen)
	t.Setenv(fakeSays, answer)
	client := fakeClient(t, "holds")
	if err := client.start(); err != nil {
		t.Fatal(err)
	}
	return client, func() []string {
		data, _ := os.ReadFile(seen)
		return strings.Split(strings.TrimSpace(string(data)), "\n")
	}
}

func TestTheClientIsHeldByItsOwnAnswer(t *testing.T) {
	client, seen := holdingClient(t, "taskto-held 99 yes\ntaskto-held 1 yes\n")
	panel := testPanel(t, client)
	release, idle := panel.quiet()
	if !idle {
		t.Fatal("the client's yes was not heard")
	}
	if panel.starting.TryLock() {
		t.Fatal("something else can start the client during the update")
	}
	release()
	eventually(t, "the client went on", func() bool { return slices.Equal(seen(), []string{"hold 1", "resume"}) })
	if !panel.starting.TryLock() {
		t.Fatal("the client can't be started any more")
	}
	if strings.Contains(logged(client), "taskto-held") {
		t.Error("the answer is shown in the log")
	}
}

func TestABusyOrSilentClientIsNotHeld(t *testing.T) {
	for _, answer := range []string{"taskto-held 1 no\n", "taskto-held 2 yes\n", ""} {
		client, seen := holdingClient(t, answer)
		if _, idle := client.hold(200 * time.Millisecond); idle {
			t.Errorf("%q counted as idle", answer)
		}
		if answer != "taskto-held 1 no\n" {
			eventually(t, "a client that didn't answer goes on", func() bool { return slices.Contains(seen(), "resume") })
		}
		client.stop()
	}
	if _, idle := newLocalClient("none", func() {}).hold(time.Millisecond); !idle {
		t.Error("a client that doesn't run is busy")
	}
}
