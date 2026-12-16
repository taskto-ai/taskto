//go:build linux || darwin

package cliworker_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func identityTrust(m *cliworker.NodeMode) { m.Trust = func(path string) string { return path } }

func privateDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "held")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func realFake(t *testing.T, name string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(privateDir(t), name)
	if err := os.Link(exe, path); err != nil {
		data, rerr := os.ReadFile(exe)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if err := os.WriteFile(path, data, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestANodeStartsATurnAndAProbeFromTheCheckedFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the helper refuses to run a program as root")
	}
	fake := realFake(t, "claude")
	h := newNode(t, func(m *cliworker.NodeMode, c *cliworker.Config) {
		identityTrust(m)
		c.Bins[cliworker.Claude] = fake
	})
	d := h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	done := last(h.run(t, nspec("held-turn", 1, cliworker.Claude, "hi")))
	if done.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", done)
	}
	if calls := clitest.Calls(t, d.Config(cliworker.Claude)); len(calls) != 1 {
		t.Fatalf("calls = %d", len(calls))
	}
	health, err := h.w.NodeHealth()
	if err != nil {
		t.Fatal(err)
	}
	if got := health.CLIs[cliworker.Claude]; !got.Found || got.Version != "claude 1.2.3 (fake)" {
		t.Errorf("claude = %+v", got)
	}
}

func TestANodeThatChecksProgramsRefusesALinkAsTheTurnsProgram(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the helper refuses to run a program as root")
	}
	h := newNode(t, func(m *cliworker.NodeMode, _ *cliworker.Config) { identityTrust(m) })
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	done := last(h.run(t, nspec("held-link", 1, cliworker.Claude, "hi")))
	if done.Status == cliworker.StatusOK {
		t.Fatalf("a program that is a link was started: %+v", done)
	}
	if strings.Contains(done.Text, filepath.Dir(h.fakes["claude"])) {
		t.Errorf("the failure names the program's folder: %q", done.Text)
	}
}

func TestANodeThatChecksProgramsRefusesALinkAsTheProbesProgram(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the helper refuses to run a program as root")
	}
	h := newNode(t, func(m *cliworker.NodeMode, _ *cliworker.Config) { identityTrust(m) })
	health, err := h.w.NodeHealth()
	if err != nil {
		t.Fatal(err)
	}
	if got := health.CLIs[cliworker.Claude]; got.Version != "" {
		t.Errorf("a program that is a link was probed: %+v", got)
	}
}

func TestANodeWithNoProgramCheckStartsProgramsByPathAsBefore(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the helper refuses to run a program as root")
	}
	h := newNode(t, nil)
	health, err := h.w.NodeHealth()
	if err != nil {
		t.Fatal(err)
	}
	if got := health.CLIs[cliworker.Claude]; got.Version != "claude 1.2.3 (fake)" {
		t.Errorf("claude = %+v", got)
	}
}

func TestAScriptThatFindsItsSiblingsByItsOwnNameRunsInATurnAndAProbe(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the helper refuses to run a program as root")
	}
	dir := privateDir(t)
	marker := filepath.Join(dir, "ran")
	if err := os.WriteFile(filepath.Join(dir, "sibling"), []byte("#!/bin/sh\necho 4.5.6\ntouch '"+marker+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	prog := filepath.Join(dir, "claude")
	if err := os.WriteFile(prog, []byte("#!/bin/sh\nexec \"$(dirname \"$0\")/sibling\" \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	h := newNode(t, func(m *cliworker.NodeMode, c *cliworker.Config) {
		identityTrust(m)
		c.Bins[cliworker.Claude] = prog
	})
	health, err := h.w.NodeHealth()
	if err != nil {
		t.Fatal(err)
	}
	if got := health.CLIs[cliworker.Claude]; got.Version != "4.5.6" {
		t.Fatalf("the probe: %+v", got)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatalf("the probe never reached the sibling: %v", err)
	}
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	h.run(t, nspec("held-script", 1, cliworker.Claude, "hi"))
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the turn never reached the sibling: %v", err)
	}
}

func TestAnNpmStyleLauncherRunsInATurnAndAProbe(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the helper refuses to run a program as root")
	}
	if _, err := os.Stat("/usr/bin/node"); err != nil {
		t.Skip("no node on the helper's fixed PATH")
	}
	dir := privateDir(t)
	marker := filepath.Join(dir, "ran")
	if err := os.WriteFile(filepath.Join(dir, "lib.js"), []byte("exports.version = '7.8.9'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	launcher := "#!/usr/bin/env node\nconst lib = require('./lib.js')\nrequire('fs').writeFileSync('" + marker + "', lib.version)\nconsole.log(lib.version)\n"
	prog := filepath.Join(dir, "claude")
	if err := os.WriteFile(prog, []byte(launcher), 0o700); err != nil {
		t.Fatal(err)
	}
	h := newNode(t, func(m *cliworker.NodeMode, c *cliworker.Config) {
		identityTrust(m)
		c.Bins[cliworker.Claude] = prog
	})
	health, err := h.w.NodeHealth()
	if err != nil {
		t.Fatal(err)
	}
	if got := health.CLIs[cliworker.Claude]; got.Version != "7.8.9" {
		t.Fatalf("the probe: %+v", got)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatalf("the probe never ran the launcher's body: %v", err)
	}
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	h.run(t, nspec("held-npm", 1, cliworker.Claude, "hi"))
	if got, err := os.ReadFile(marker); err != nil || string(got) != "7.8.9" {
		t.Fatalf("the turn: %q %v", got, err)
	}
}
