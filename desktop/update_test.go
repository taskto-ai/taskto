package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
	fetched  int
}

func (s *fakeSource) LatestApp(context.Context, update.AppKind) (update.Release, error) {
	return s.rel, s.err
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
	agreed   bool
	why      updateReason
	prepared error
	handed   []journal
	failHand error
	released int
	quits    int
}

func newUpdaterTest(t *testing.T, running, offered string) *updaterTest {
	t.Helper()
	f := &updaterTest{from: &fakeSource{rel: releaseOf(offered)}, auto: true}
	f.updater = &updater{
		version: running, place: place{kind: update.AppImage, target: "/a/taskto.AppImage"}, source: f.from, folder: updateFolder(filepath.Join(t.TempDir(), "updates")),
		auto:  func() bool { return f.auto },
		facts: func() (bool, bool, bool) { return true, true, f.window },
		quiet: func() (func(), bool) {
			if f.busy {
				return nil, false
			}
			return func() { f.released++ }, true
		},
		agrees:  func() (bool, updateReason) { return f.agreed, f.why },
		prepare: func(context.Context, journal, updateFolder) error { return f.prepared },
		handOff: func(j journal) error { f.handed = append(f.handed, j); return f.failHand },
		quit:    func() { f.quits++ }, changed: func() {},
	}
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
		{nil, errors.New("it says another version"), reasonPackage},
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
	for _, running := range []*nodeactivity.Report{nil, {}} {
		if agreed, reason := agreesToUpdate(running, ask); agreed || reason != reasonWork {
			t.Errorf("%+v: %v %q", running, agreed, reason)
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
	f.wants(t, updateFailed, "v1.1.0", reasonInstall)
	f.installWhenIdle()
	if f.quits != 0 || f.released != 1 || len(f.handed) != 1 {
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
