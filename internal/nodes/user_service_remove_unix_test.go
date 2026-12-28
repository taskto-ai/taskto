//go:build linux || darwin

package nodes

import (
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/nodeactivity"
)

func removerOf(f *serviceFixture) serviceRemover {
	return serviceRemover{
		userServiceHost: f.host,
		working:         func(string) ([]nodeactivity.Item, error) { return nil, nil },
		endWait:         200 * time.Millisecond,
	}
}

func keptFiles(t *testing.T, f *serviceFixture) map[string]string {
	t.Helper()
	kept := map[string]string{}
	err := filepath.WalkDir(f.state.Path, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == filepath.Dir(f.host.programPath()) {
			return fs.SkipDir
		}
		if entry.Type().IsRegular() && !isStateLock(entry.Name()) && entry.Name() != installLockName && entry.Name() != updateRequestName {
			info, err := entry.Info()
			if err != nil {
				return err
			}
			kept[path] = info.Mode().String() + readFile(t, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{gateCredentialName, nodeConfigFile, filepath.Join("browser", "profile", "cookie")} {
		if kept[filepath.Join(f.state.Path, name)] == "" {
			t.Fatalf("%s is not among the files compared", name)
		}
	}
	return kept
}

func wantState(t *testing.T, r serviceRemover, want ServiceState) {
	t.Helper()
	if status, err := r.status(); err != nil || status.State != want {
		t.Fatalf("the state is %q (%v), want %q", status.State, err, want)
	}
}

func TestTheServiceStateIsNoneUserOrProtectedAndReadingItMakesNothing(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		r := removerOf(f)
		r.working = func(string) ([]nodeactivity.Item, error) {
			return []nodeactivity.Item{{Kind: nodeactivity.Turn}}, nil
		}
		wantState(t, r, ServiceNone)
		if missing := firstMissing(f.home, f.host.backend.programSteps()); missing == f.host.programPath() {
			t.Fatal("the fixture already has the program")
		}
		installedFixture(t, f, kit)
		status, err := r.status()
		if err != nil || status.State != ServiceUser || len(status.Running) != 1 {
			t.Fatalf("%+v %v", status, err)
		}
		if err := os.WriteFile(f.host.marker, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		status, err = r.status()
		if err != nil || status.State != ServiceProtected || status.Running == nil || len(status.Running) != 0 {
			t.Fatalf("%+v %v", status, err)
		}
		r.euid = func() int { return 0 }
		if _, err := r.status(); !errors.Is(err, errUserRoot) {
			t.Fatalf("root: %v", err)
		}
		for _, call := range kit.tool.calls {
			if !readsTheService.MatchString(call) {
				t.Fatalf("a status ran %q", call)
			}
		}
	})
}

var readsTheService = regexp.MustCompile(`^(systemctl --user (is-enabled|is-active|show) |launchctl print(-disabled)? )`)

func TestTheServiceStatusSaysWhetherTheServiceRunsAndNeverGuessesThatItDoes(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		r := removerOf(f)
		kit.tool.reply = kit.healthy
		if status, err := r.status(); err != nil || status.Active || len(kit.tool.calls) != 0 {
			t.Fatalf("no service: %+v %v, and it ran %v", status, err, kit.tool.calls)
		}
		installedFixture(t, f, kit)
		kit.tool.reply = kit.healthy
		if status, err := r.status(); err != nil || status.State != ServiceUser || !status.Active {
			t.Fatalf("a service that runs: %+v %v", status, err)
		}
		r.done = func(string) error { return errors.New("cut off") }
		if r.remove() == nil {
			t.Fatal("the removal was not cut off")
		}
		for name, reply := range map[string]func(string) (string, error){
			"stopped":    func(string) (string, error) { return "inactive\n", errors.New("exit status 3") },
			"unreadable": func(string) (string, error) { return "", errors.New("no session bus") },
		} {
			kit.tool.reply = reply
			if status, err := r.status(); err != nil || status.State != ServiceUser || status.Active {
				t.Fatalf("%s after a removal was cut off: %+v %v", name, status, err)
			}
		}
	})
}

func TestTheRemovalSeesTheLiveWorkInTheDirectoriesTheNodeUses(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the agent browser never runs as root")
	}
	a := newTerminalComputer(t, clitest.Scenario{SleepMS: 60000})
	r, err := productionServiceRemover(io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	want := func(when string, kinds ...nodeactivity.Kind) {
		t.Helper()
		var seen []nodeactivity.Item
		eventuallyWithin(t, 30*time.Second, when, func() bool {
			seen, err = r.working(a.state)
			if err != nil {
				t.Fatalf("%s: %v", when, err)
			}
			return slices.EqualFunc(seen, kinds, func(item nodeactivity.Item, kind nodeactivity.Kind) bool { return item.Kind == kind })
		})
	}
	want("nothing to run")

	a.switchTerminals(true)
	a.openShell("home")
	want("the terminal", nodeactivity.Terminal)
	a.switchTerminals(false)
	want("the terminal to end")

	if runtime.GOOS == "linux" {
		seeTheLiveBrowser(t, a.state, want)
	}
	a.startTurn(t.Context(), a.conversation(), "t1", "hello")
	want("the turn", nodeactivity.Turn)
}

func seeTheLiveBrowser(t *testing.T, state string, want func(when string, kinds ...nodeactivity.Kind)) {
	t.Helper()
	chrome := filepath.Join(realTempDir(t), "chrome")
	if err := os.WriteFile(chrome, []byte("#!/bin/sh\nexec /bin/sleep 60\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	host := &browser.DesktopHost{State: state, Chrome: chrome}
	cmd, err := host.Start(testAccount, browser.ProcSpec{Program: browser.Chromium, Kind: browser.Testing}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(ended)
	}()
	end := func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-ended
	}
	defer end()
	want("the browser", nodeactivity.Browser)
	runtime.KeepAlive(host)
	end()
	want("the browser to end")
}

func TestRemovingTheServiceKeepsThePairingByteForByte(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		installedFixture(t, f, kit)
		kit.tool.reply = kit.healthy
		bin := filepath.Dir(f.host.programPath())
		for _, name := range []string{"taskto.previous", updateStagedName, ".new-1", ".staging-1", ".archive-1", "mine.txt"} {
			if err := os.WriteFile(filepath.Join(bin, name), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(f.state.Path, updateRequestName), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		before := keptFiles(t, f)
		r := removerOf(f)
		if err := r.remove(); err != nil {
			t.Fatal(err)
		}
		if !maps.Equal(before, keptFiles(t, f)) {
			t.Fatal("a file of the pairing changed")
		}
		left, err := os.ReadDir(bin)
		if err != nil || len(left) != 1 || left[0].Name() != "mine.txt" {
			t.Fatalf("the program directory holds %v (%v)", left, err)
		}
		if _, err := os.Lstat(filepath.Join(f.state.Path, updateRequestName)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("the update request: %v", err)
		}
		if !strings.Contains(strings.Join(kit.tool.calls, "\n"), kit.stop[len(kit.stop)-1]) {
			t.Fatalf("the service was not stopped: %v", kit.tool.calls)
		}
		if strings.Contains(strings.Join(kit.tool.calls, "\n"), "linger") {
			t.Fatalf("linger was changed: %v", kit.tool.calls)
		}
		if strings.Contains(f.out.String(), "loginctl disable-linger") != (kit.name == "systemd") {
			t.Fatalf("what is said of linger: %q", f.out)
		}
		wantState(t, r, ServiceNone)
		kit.tool.calls = nil
		f.out.Reset()
		if err := r.remove(); err != nil || len(kit.tool.calls) != 0 || !strings.Contains(f.out.String(), serviceGoneText) {
			t.Fatalf("the second run: %v %v %q", err, kit.tool.calls, f.out)
		}
	})
}

func TestARemovalCutOffAfterAnyStepIsFinishedByRunningItAgain(t *testing.T) {
	steps := []string{"stop the service", "wait for the node to end", "remove the service's update request", "remove the copy of the program", "remove the service"}
	for cut, name := range steps {
		eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
			installedFixture(t, f, kit)
			kit.tool.reply = kit.healthy
			before := keptFiles(t, f)
			r := removerOf(f)
			r.privileges = func() error { return errNodeRoot }
			var done []string
			r.done = func(step string) error {
				if done = append(done, step); step == name {
					return errors.New("cut off")
				}
				return nil
			}
			if err := r.remove(); err == nil || strings.Join(done, "|") != strings.Join(steps[:cut+1], "|") {
				t.Fatalf("the steps before the cut: %q %v", done, err)
			}
			want := ServiceUser
			if cut == len(steps)-1 {
				want = ServiceNone
			}
			wantState(t, r, want)
			if !maps.Equal(before, keptFiles(t, f)) {
				t.Fatal("the cut changed the pairing")
			}
			r.done = nil
			if err := r.remove(); err != nil {
				t.Fatal(err)
			}
			wantState(t, r, ServiceNone)
			if _, err := os.Lstat(f.host.programPath()); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("the program copy: %v", err)
			}
			if !maps.Equal(before, keptFiles(t, f)) {
				t.Fatal("the second run changed the pairing")
			}
		})
	}
}

func TestARefusedRemovalChangesNothing(t *testing.T) {
	refusals := map[string]struct {
		change func(t *testing.T, f *serviceFixture, r *serviceRemover)
		says   string
	}{
		"root": {func(_ *testing.T, _ *serviceFixture, r *serviceRemover) { r.euid = func() int { return 0 } }, "not as root"},
		"protected": {func(t *testing.T, f *serviceFixture, _ *serviceRemover) {
			if err := os.WriteFile(f.host.marker, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}, errUserModeProtected.Error()},
		"another service": {func(t *testing.T, f *serviceFixture, _ *serviceRemover) {
			path := f.host.unitPath()
			if err := os.WriteFile(path, []byte(readFile(t, path)+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, errServiceForeign.Error()},
		"a link": {func(t *testing.T, f *serviceFixture, _ *serviceRemover) {
			path, target := f.host.unitPath(), filepath.Join(f.home, "elsewhere")
			if err := os.Rename(path, target); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
		}, errServiceForeign.Error()},
		"work": {func(_ *testing.T, _ *serviceFixture, r *serviceRemover) {
			r.working = func(string) ([]nodeactivity.Item, error) {
				return []nodeactivity.Item{{Kind: nodeactivity.Turn}, {Kind: nodeactivity.Turn}, {Kind: nodeactivity.Terminal}}, nil
			}
		}, "2 agent turns, 1 terminal"},
		"unknown work": {func(_ *testing.T, _ *serviceFixture, r *serviceRemover) {
			r.working = func(string) ([]nodeactivity.Item, error) { return nil, errors.New("unreadable") }
		}, "unreadable"},
	}
	for name, refusal := range refusals {
		t.Run(name, func(t *testing.T) {
			eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
				installedFixture(t, f, kit)
				kit.tool.reply = kit.healthy
				r := removerOf(f)
				refusal.change(t, f, &r)
				before, unit := keptFiles(t, f), readFile(t, f.host.unitPath())
				if err := r.remove(); err == nil || !strings.Contains(err.Error(), refusal.says) {
					t.Fatalf("the removal: %v", err)
				}
				if len(kit.tool.calls) != 0 || !maps.Equal(before, keptFiles(t, f)) || readFile(t, f.host.unitPath()) != unit || readFile(t, f.host.programPath()) != "the program" {
					t.Fatalf("something changed: %v", kit.tool.calls)
				}
			})
		})
	}
}

func TestTheRemovalWaitsForWorkThatIsJustEnding(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		installedFixture(t, f, kit)
		kit.tool.reply = kit.healthy
		r, asked := removerOf(f), 0
		r.workWait = 10 * time.Second
		r.working = func(string) ([]nodeactivity.Item, error) {
			if asked++; asked < 3 {
				return []nodeactivity.Item{{Kind: nodeactivity.SignIn}}, nil
			}
			return nil, nil
		}
		if err := r.remove(); err != nil || asked != 3 {
			t.Fatalf("asked %d times: %v", asked, err)
		}
	})
}

func TestTheRemovalWaitsForTheOldNodeToLeaveItsLock(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		installedFixture(t, f, kit)
		kit.tool.reply = kit.healthy
		release, err := LockNodeState(f.state)
		if err != nil {
			t.Fatal(err)
		}
		r := removerOf(f)
		if err := r.remove(); !errors.Is(err, errServeRunning) {
			t.Fatalf("a node that stays: %v", err)
		}
		if readFile(t, f.host.programPath()) != "the program" {
			t.Fatal("the program was removed under a running node")
		}
		wantState(t, r, ServiceUser)
		r.endWait = 10 * time.Second
		r.done = func(step string) error {
			if step == "stop the service" {
				time.AfterFunc(150*time.Millisecond, release)
			}
			return nil
		}
		if err := r.remove(); err != nil {
			t.Fatal(err)
		}
		again, err := LockNodeState(f.state)
		if err != nil {
			t.Fatalf("the app's node can't start: %v", err)
		}
		again()
	})
}

func TestABackgroundJobIsWorkAlsoWithNoNodeAndNoService(t *testing.T) {
	state := t.TempDir()
	if live, err := liveWorkIn(filepath.Join(state, "none")); live == nil || len(live) != 0 || err != nil {
		t.Fatalf("a computer with no node: %+v %v", live, err)
	}
	job := filepath.Join(state, "jobs", "j"+strings.Repeat("a", 32))
	if err := os.MkdirAll(job, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(job, "state.json"), []byte(`{"status":"running","pid":1,"started":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if live, err := liveWorkIn(state); len(live) != 0 || err != nil {
		t.Fatalf("a job whose supervisor is gone: %+v %v", live, err)
	}
	held, err := os.Create(filepath.Join(job, "lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if live, err := liveWorkIn(state); len(live) != 1 || live[0].Kind != nodeactivity.Job || err != nil {
		t.Fatalf("%+v %v", live, err)
	}
}
