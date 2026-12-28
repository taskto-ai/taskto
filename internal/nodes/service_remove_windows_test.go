package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"

	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/nodeactivity"
	"taskto.ai/taskto/internal/nodeterminals"
	"taskto.ai/taskto/internal/privcheck"
)

func windowsRemover(t *testing.T) (serviceRemover, *userInstaller, *installProbe) {
	t.Helper()
	i, probe := testInstaller(t)
	if err := i.install(); err != nil {
		t.Fatal(err)
	}
	writeWindowsRecord(t, i.state, windowsUserRecord())
	profile := filepath.Join(i.state.Path, "browser")
	if err := i.state.policy().EnsureDir(profile); err != nil {
		t.Fatal(err)
	}
	if err := i.state.policy().WriteNew(profile, "cookie", []byte("x")); err != nil {
		t.Fatal(err)
	}
	probe.said = nil
	return serviceRemover{
		protected: func() error { return nil },
		entry:     i.entry,
		open:      func() (*NodeState, error) { return openNodeStateAt(i.state.root, i.state.owner) },
		installer: func(state *NodeState) userInstaller {
			with := i
			with.state, with.keeper.state = state, state
			return with
		},
		working: func(*NodeState) ([]nodeactivity.Item, error) { return nil, nil },
	}, &i, probe
}

func windowsKeptFiles(t *testing.T, i *userInstaller) map[string]string {
	t.Helper()
	kept := map[string]string{}
	for _, dir := range []string{i.state.Path, filepath.Join(i.state.Path, "browser")} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if entry.IsDir() || strings.HasSuffix(entry.Name(), ".lock") || entry.Name() == updateRequestName {
				continue
			}
			data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
			if err != nil {
				t.Fatal(err)
			}
			kept[filepath.Join(dir, entry.Name())] = string(data)
		}
	}
	for _, name := range []string{windowsCredentialName, filepath.Join("browser", "cookie")} {
		if kept[filepath.Join(i.state.Path, name)] == "" {
			t.Fatalf("%s is not among the files compared: %v", name, slices.Collect(maps.Keys(kept)))
		}
	}
	return kept
}

func wantWindowsState(t *testing.T, r serviceRemover, want ServiceState) {
	t.Helper()
	if status, err := r.status(); err != nil || status.State != want {
		t.Fatalf("the state is %q (%v), want %q", status.State, err, want)
	}
}

func TestWindowsUserServiceRemovalKeepsThePairingByteForByte(t *testing.T) {
	r, i, probe := windowsRemover(t)
	wantWindowsState(t, r, ServiceUser)
	before := windowsKeptFiles(t, i)
	mine := filepath.Join(i.binDir(), "mine.txt")
	if err := os.WriteFile(mine, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.remove(i.out); err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(before, windowsKeptFiles(t, i)) {
		t.Fatal("a file of the pairing changed")
	}
	left, err := os.ReadDir(i.binDir())
	if err != nil || len(left) != 1 || left[0].Name() != "mine.txt" {
		t.Fatalf("the program folder holds %v (%v)", left, err)
	}
	if _, err := i.entry.get(); !errors.Is(err, registry.ErrNotExist) {
		t.Fatalf("the Run value: %v", err)
	}
	wantWindowsState(t, r, ServiceNone)
	probe.said = nil
	if err := r.remove(i.out); err != nil || !slices.Equal(probe.said, []string{serviceGoneText}) {
		t.Fatalf("the second run: %v %q", err, probe.said)
	}
}

func TestWindowsUserServiceRemovalCutOffAfterAnyStepIsFinishedByRunningItAgain(t *testing.T) {
	for _, name := range []string{"stopped", "request removed", "programs removed"} {
		t.Run(name, func(t *testing.T) {
			r, i, _ := windowsRemover(t)
			before := windowsKeptFiles(t, i)
			i.privileges = func() error { return privcheck.ErrToken }
			cut := false
			i.step = func(step string) error {
				if step == name && !cut {
					cut = true
					return errors.New("cut off")
				}
				return nil
			}
			if err := r.remove(i.out); err == nil || !cut {
				t.Fatalf("the cut: %v %v", cut, err)
			}
			wantWindowsState(t, r, ServiceUser)
			if err := r.remove(i.out); err != nil {
				t.Fatal(err)
			}
			wantWindowsState(t, r, ServiceNone)
			if _, err := os.Lstat(i.launcherPath()); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the launcher: %v", err)
			}
			if !maps.Equal(before, windowsKeptFiles(t, i)) {
				t.Fatal("a file of the pairing changed")
			}
		})
	}
}

func TestWindowsUserServiceRemovalThatIsRefusedChangesNothing(t *testing.T) {
	refusals := map[string]struct {
		change func(t *testing.T, r *serviceRemover, i *userInstaller)
		says   string
	}{
		"protected": {func(_ *testing.T, r *serviceRemover, _ *userInstaller) {
			r.protected = func() error { return errUserModeProtected }
		}, errUserModeProtected.Error()},
		"another Run value": {func(t *testing.T, _ *serviceRemover, i *userInstaller) {
			if err := i.entry.set(`"C:\elsewhere\taskto-keeper.exe" keep`); err != nil {
				t.Fatal(err)
			}
		}, errServiceForeign.Error()},
		"work": {func(_ *testing.T, r *serviceRemover, _ *userInstaller) {
			r.working = func(*NodeState) ([]nodeactivity.Item, error) {
				return []nodeactivity.Item{{Kind: nodeactivity.Job}}, nil
			}
		}, "1 background job"},
		"a node that stays": {func(t *testing.T, _ *serviceRemover, i *userInstaller) {
			held, err := i.state.policy().Lock(i.state.Path, serveLockName)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = held.Close() })
		}, errNodeStillRunning.Error()},
	}
	for name, refusal := range refusals {
		t.Run(name, func(t *testing.T) {
			r, i, _ := windowsRemover(t)
			before := windowsKeptFiles(t, i)
			refusal.change(t, &r, i)
			value, err := i.entry.get()
			if err != nil {
				t.Fatal(err)
			}
			if err := r.remove(i.out); err == nil || !strings.Contains(err.Error(), refusal.says) {
				t.Fatalf("the removal: %v", err)
			}
			if after, err := i.entry.get(); err != nil || after != value {
				t.Fatalf("the Run value became %q (%v)", after, err)
			}
			if checked, err := i.checkProgram(); !checked || err != nil {
				t.Fatalf("a program was removed: %v", err)
			}
			if !maps.Equal(before, windowsKeptFiles(t, i)) {
				t.Fatal("a file of the pairing changed")
			}
		})
	}
}

func TestWindowsUserServiceStatusSeesAProtectedInstallFirst(t *testing.T) {
	r, _, _ := windowsRemover(t)
	r.protected = func() error { return errUserModeProtected }
	wantWindowsState(t, r, ServiceProtected)
	r.protected = func() error { return errors.New("unreadable") }
	if status, err := r.status(); err == nil {
		t.Fatalf("an unreadable mark became %+v", status)
	}
}

func TestWindowsUserServiceStatusSaysWhetherTheKeeperRuns(t *testing.T) {
	r, i, _ := windowsRemover(t)
	if status, err := r.status(); err != nil || status.State != ServiceUser || status.Active {
		t.Fatalf("no keeper: %+v %v", status, err)
	}
	keeper, err := i.state.policy().Lock(i.state.Path, keeperLockName)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = keeper.Close() }()
	if status, err := r.status(); err != nil || status.State != ServiceUser || !status.Active {
		t.Fatalf("a keeper runs: %+v %v", status, err)
	}
	r.protected = func() error { return errUserModeProtected }
	if status, err := r.status(); err != nil || status.Active {
		t.Fatalf("a protected install: %+v %v", status, err)
	}
}

func TestWindowsTerminalTurnAndJobAreSeenByTheServiceRemoval(t *testing.T) {
	if !runFilteredNode(t) {
		return
	}
	s := syntheticSession(t)
	state := &NodeState{Path: filepath.Dir(s.dir), owner: s.policy.Owner}
	if err := adoptPairing(state, testMark); err != nil {
		t.Fatal(err)
	}
	s.terminals = quickWindowsTerminals(state)
	switchWindows(t, state, "cmd")
	working := productionServiceRemover(func(string) {}).working
	want := func(when string, kinds ...nodeactivity.Kind) {
		t.Helper()
		var seen []nodeactivity.Item
		for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			var err error
			if seen, err = working(state); err != nil {
				t.Fatalf("%s: %v", when, err)
			}
			if slices.EqualFunc(seen, kinds, func(item nodeactivity.Item, kind nodeactivity.Kind) bool { return item.Kind == kind }) {
				return
			}
		}
		t.Fatalf("%s: saw %+v, want %v", when, seen, kinds)
	}
	serving, err := state.policy().Lock(state.Path, serveLockName)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = serving.Close() }()
	h := sessionHarness(t, s)
	tunnel := h2Client(t, h.tunnel(1))
	client, routes := cliworker.NewRemoteWith(&http.Client{Transport: tunnel}), identified{tunnel}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	want("nothing to run")

	spec := cliworker.NodeTurnSpec{ID: "live", User: testAccount.User, Identity: testAccount.Identity, CLI: cliworker.Claude, Conversation: 17, Session: "session", Prompt: "synthetic prompt", ToolsToken: strings.Repeat("b", 64), TTLMillis: 60000}
	if _, err := client.StartNodeTurn(ctx, spec); err != nil {
		t.Fatal(err)
	}
	awaitLineQuestion(t, ctx, client, spec)
	want("the turn", nodeactivity.Turn)
	if over, err := client.StopNodeTurn(ctx, testAccount, spec.ID); err != nil || !over {
		t.Fatal(over, err)
	}
	want("the turn to end")

	status, body := windowsThrough(t, routes, "POST", "/terminals", fmt.Sprintf(`{"user":%d,"kind":"shell","folder":"home","cols":120,"rows":24}`, testAccount.User))
	var opened nodeterminals.OpenReply
	if status != http.StatusOK || json.Unmarshal([]byte(body), &opened) != nil {
		t.Fatalf("open: %d %s", status, body)
	}
	want("the terminal", nodeactivity.Terminal)
	windowsThrough(t, routes, "POST", "/terminals/"+opened.ID+"/close", fmt.Sprintf(`{"user":%d}`, testAccount.User))
	want("the terminal to end")

	job := "j" + strings.Repeat("ab", 16)
	start := fmt.Sprintf(`{"user":%d,"job":%q,"conversation":3,"command":"ping -n 60 127.0.0.1","deadline":%d}`, testAccount.User, job, time.Now().Add(time.Hour).UnixMilli())
	if status, body := windowsThrough(t, routes, "POST", "/jobs", start); status != http.StatusOK {
		t.Fatalf("job: %d %s", status, body)
	}
	want("the job", nodeactivity.Job)
	if status, body := windowsThrough(t, routes, "POST", fmt.Sprintf("/jobs/%s/stop?user=%d", job, testAccount.User), ""); status != http.StatusOK {
		t.Fatalf("stop the job: %d %s", status, body)
	}
	want("the job to end")

	browsers := browser.DesktopPaths(state.Path).Root
	if err := state.policy().EnsureDir(browsers); err != nil {
		t.Fatal(err)
	}
	held, err := state.policy().Lock(browsers, string(browser.Testing)+".lock")
	if err != nil {
		t.Fatal(err)
	}
	want("the browser", nodeactivity.Browser)
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	want("the browser to end")
}

func TestWindowsUserServiceReadsOpenWorkFromTheSessionLogWhileANodeServes(t *testing.T) {
	state := windowsUserState(t)
	logs := filepath.Join(state.Path, "logs")
	if err := state.policy().EnsureDir(logs); err != nil {
		t.Fatal(err)
	}
	log := "t started\nt turn-start\nt ended\nt started\nt turn-start\nt turn-start\nt turn-finished\nt login-start\nt files-put\n"
	if err := state.policy().WriteNew(logs, "session.log", []byte(log)); err != nil {
		t.Fatal(err)
	}
	if open, err := state.sessionWork(); err != nil || len(open) != 0 {
		t.Fatalf("no node runs: %v %v", open, err)
	}
	held, err := state.policy().Lock(state.Path, serveLockName)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	open, err := state.sessionWork()
	if want := []nodeactivity.Item{{Kind: nodeactivity.Turn}, {Kind: nodeactivity.SignIn}}; err != nil || !slices.Equal(open, want) {
		t.Fatalf("a node runs: %v %v", open, err)
	}
}

func TestWindowsUserWithNoNodeYetHasNoWork(t *testing.T) {
	if open, err := workOfThisNode(windowsUserState(t)); err != nil || open == nil || len(open) != 0 {
		t.Fatalf("%+v %v", open, err)
	}
}

func TestWindowsUserServiceProgramNamesAreTheInstallsOnly(t *testing.T) {
	for _, name := range []string{pointerName, userLauncherName, stagingPrefix + "1"} {
		if !isInstalledProgram(name) {
			t.Errorf("%q is the install's", name)
		}
	}
	for _, name := range []string{"mine.txt", "taskto.exe.bak", ""} {
		if isInstalledProgram(name) {
			t.Errorf("%q is not the install's", name)
		}
	}
}
