package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/browser"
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
