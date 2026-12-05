package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/nodes"
)

func nodeStateFixture(t *testing.T, settings string) func() (string, error) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "n")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if settings != "" {
		if err := os.WriteFile(filepath.Join(dir, "browser.json"), []byte(settings), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return func() (string, error) { return dir, nil }
}

func TestNodeRunMergesFlagsAndSettings(t *testing.T) {
	for name, tc := range map[string]struct {
		settings string
		given    nodes.NodeOptions
		chrome   string
		lan      bool
	}{
		"nothing":                   {},
		"the file only":             {settings: `{"chrome":"/opt/file/chrome","allow_lan":true}`, chrome: "/opt/file/chrome", lan: true},
		"a flag wins over the file": {settings: `{"chrome":"/opt/file/chrome"}`, given: nodes.NodeOptions{Chrome: "/opt/flag/chrome"}, chrome: "/opt/flag/chrome"},
		"the lan flag alone":        {given: nodes.NodeOptions{AllowLAN: true}, lan: true},
		"the lan flag and the file": {settings: `{"allow_lan":false}`, given: nodes.NodeOptions{AllowLAN: true}, lan: true},
		"the file's lan only":       {settings: `{"allow_lan":true}`, lan: true},
	} {
		t.Run(name, func(t *testing.T) {
			stateDir := nodeStateFixture(t, tc.settings)
			got, err := withNodeBrowser(tc.given, stateDir)
			if err != nil {
				t.Fatal(err)
			}
			state, _ := stateDir()
			if got.Chrome != tc.chrome || got.AllowLAN != tc.lan || got.State != state || got.Browsers == nil {
				t.Errorf("%+v", got)
			}
		})
	}
}

func TestNodeRunRefusesDamagedSettingsAndAStateItCannotFind(t *testing.T) {
	for name, settings := range map[string]string{
		"unknown field": `{"proxy":"x"}`,
		"relative path": `{"chrome":"chrome"}`,
		"not an object": `[]`,
	} {
		if got, err := withNodeBrowser(nodes.NodeOptions{}, nodeStateFixture(t, settings)); err == nil || got.Browsers != nil {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
	failing := func() (string, error) { return "", errors.New("no home") }
	if _, err := withNodeBrowser(nodes.NodeOptions{}, failing); err == nil {
		t.Error("a node without a state directory started")
	}
}

func browserStateFixture(t *testing.T) (string, string) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "f")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	downloads := filepath.Join(dir, "browser", "downloads", "personal")
	if err := os.MkdirAll(downloads, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{filepath.Join(dir, "browser"), filepath.Join(dir, "browser", "downloads"), downloads} {
		if err := os.Chmod(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return dir, downloads
}

func TestFactorySweepsDownloadsAtStartAndBuildsAFilteredManager(t *testing.T) {
	state, downloads := browserStateFixture(t)
	old, fresh := filepath.Join(downloads, "old.bin"), filepath.Join(downloads, "fresh.bin")
	for _, f := range []string{old, fresh} {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	week := time.Now().Add(-8 * 24 * time.Hour)
	if err := os.Chtimes(old, week, week); err != nil {
		t.Fatal(err)
	}
	host := &browser.DesktopHost{State: state, Filtered: true}
	b, stop, err := desktopBrowsers(nodes.NodeBrowserSpec{Host: host})
	if err != nil || b == nil || stop == nil {
		t.Fatalf("%v %v", b, err)
	}
	defer stop()
	if _, err := os.Stat(old); err == nil {
		t.Error("a download older than a week was kept")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Errorf("a fresh download was removed: %v", err)
	}
}

func TestFactoryLogsAFailedSweepAndStillServes(t *testing.T) {
	logs := captureLog(t)
	state, _ := browserStateFixture(t)
	if err := os.WriteFile(filepath.Join(state, "browser", "personal.pid"), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	host := &browser.DesktopHost{State: state, Filtered: true}
	b, stop, err := desktopBrowsers(nodes.NodeBrowserSpec{Host: host})
	if err != nil || b == nil {
		t.Fatalf("%v %v", b, err)
	}
	defer stop()
	if !strings.Contains(logs.String(), "an earlier Chrome could not be stopped") {
		t.Errorf("the sweep's failure was not logged: %s", logs.String())
	}
	if _, err := os.Stat(filepath.Join(state, "browser", "personal.pid")); err != nil {
		t.Errorf("the damaged record was removed: %v", err)
	}
}

func TestFactoryManagerStartsBehindTheFilterAndNeverWithout(t *testing.T) {
	state, _ := browserStateFixture(t)
	host := &browser.DesktopHost{State: state, Chrome: filepath.Join(state, "no-such-chrome"), Filtered: true}
	b, stop, err := desktopBrowsers(nodes.NodeBrowserSpec{Host: host})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	account := cliowner.Account{User: 1, Identity: strings.Repeat("1", 32)}
	err = b.Start(context.Background(), account, browser.Testing)
	if err == nil {
		t.Fatal("a start with no Chrome succeeded")
	}
	if errors.Is(err, browser.ErrUnfiltered) {
		t.Fatalf("the factory's manager asked the host for a browser without the filter: %v", err)
	}
}

func TestNodeRunReadsThePersonsSettingsBeforeItServes(t *testing.T) {
	for name, tc := range map[string]struct {
		settings string
		args     []string
		chrome   string
		lan      bool
		refused  bool
	}{
		"no flags and no file":      {},
		"no flags and a valid file": {settings: `{"chrome":"/opt/file/chrome","allow_lan":true}`, chrome: "/opt/file/chrome", lan: true},
		"a flag and a valid file":   {settings: `{"chrome":"/opt/file/chrome"}`, args: []string{"--chrome", "/opt/flag/chrome"}, chrome: "/opt/flag/chrome"},
		"a damaged file":            {settings: `{"chrome":1}`, refused: true},
		"an unknown field":          {settings: `{"proxy":"x"}`, refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			stateDir := nodeStateFixture(t, tc.settings)
			var got *nodes.NodeOptions
			prevDir, prevEntry := nodeStateDir, nodeRunEntry
			nodeStateDir = stateDir
			nodeRunEntry = func(o nodes.NodeOptions) error { got = &o; return nil }
			t.Cleanup(func() { nodeStateDir, nodeRunEntry = prevDir, prevEntry })
			err := runNodeGate(append([]string{"run"}, tc.args...))
			if tc.refused {
				if err == nil || got != nil {
					t.Fatalf("a damaged file: %v, entered %v", err, got != nil)
				}
				return
			}
			state, _ := stateDir()
			if err != nil || got == nil {
				t.Fatalf("%v", err)
			}
			if got.Chrome != tc.chrome || got.AllowLAN != tc.lan || got.State != state || got.Browsers == nil {
				t.Errorf("%+v", *got)
			}
		})
	}
}

func TestNodeRunOfAFreshPairingStartsTheNodeWithTheHomeConnectionsStateDirectory(t *testing.T) {
	stateDir := nodeStateFixture(t, "")
	state, _ := stateDir()
	oldState, oldEntry := nodeStateDir, nodeRunEntry
	t.Cleanup(func() { nodeStateDir, nodeRunEntry = oldState, oldEntry })
	nodeStateDir = stateDir
	var started []nodes.NodeOptions
	nodeRunEntry = func(opts nodes.NodeOptions) error {
		started = append(started, opts)
		return nil
	}
	if err := runNodeGate([]string{"run"}); err != nil {
		t.Fatal(err)
	}
	if len(started) != 1 {
		t.Fatalf("the node was started %d times", len(started))
	}
	if started[0].HomeState != state || started[0].State != state || started[0].Browsers == nil {
		t.Fatalf("the home connection is not wired to the node's state directory: %+v", started[0])
	}
}

func TestNodeRunGivesTheHomeConnectionTheSameDirectoryWhateverTheFlagsAre(t *testing.T) {
	for name, given := range map[string]nodes.NodeOptions{
		"no flags":      {},
		"a chrome flag": {Chrome: "/opt/flag/chrome"},
		"the lan flag":  {AllowLAN: true},
	} {
		stateDir := nodeStateFixture(t, "")
		state, _ := stateDir()
		got, err := withNodeBrowser(given, stateDir)
		if err != nil || got.HomeState != state {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
}
