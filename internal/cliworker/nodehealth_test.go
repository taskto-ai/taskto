//go:build unix

package cliworker_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
)

func script(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cli")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func healthNode(t *testing.T, bins map[cliworker.CLI]string, tune func(*cliworker.NodeMode)) *cliworker.Worker {
	t.Helper()
	mode := cliworker.NodeMode{StateDir: t.TempDir(), WorkDir: t.TempDir()}
	if tune != nil {
		tune(&mode)
	}
	w, err := cliworker.New(cliworker.Config{Node: &mode, Bins: bins, Path: "/usr/bin:/bin", Helper: helperPath(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	return w
}

func helperPath(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

func TestNodeHealthReportsEachCLIAndItsVersion(t *testing.T) {
	h := newNode(t, func(m *cliworker.NodeMode, _ *cliworker.Config) { m.AllowUnprompted = true })
	health, err := h.w.NodeHealth()
	if err != nil {
		t.Fatal(err)
	}
	if health.AllowUnprompted != true || health.Boot == "" || len(health.CLIs) != len(cliworker.CLIs) {
		t.Fatalf("health = %+v", health)
	}
	for _, cli := range cliworker.CLIs {
		if got := health.CLIs[cli]; !got.Found || got.Version != string(cli)+" 1.2.3 (fake)" {
			t.Errorf("%s = %+v", cli, got)
		}
	}
	again, _ := h.w.NodeHealth()
	if again.Boot != health.Boot {
		t.Errorf("the boot id changed between two calls: %q, %q", health.Boot, again.Boot)
	}
	if other := newNode(t, nil); func() bool { o, _ := other.w.NodeHealth(); return o.Boot == health.Boot }() {
		t.Error("two workers share a boot id")
	}
}

func TestNodeHealthOfAWorkerThatIsNotANodes(t *testing.T) {
	h := newHarness(t, nil)
	if _, err := h.w.NodeHealth(); err == nil {
		t.Fatal("a container worker answered a node's health")
	}
}

func TestNodeHealthMissingExecutableIsNotFound(t *testing.T) {
	w := healthNode(t, map[cliworker.CLI]string{cliworker.Claude: "/no/such/claude"}, nil)
	health, err := w.NodeHealth()
	if err != nil {
		t.Fatal(err)
	}
	for cli, got := range health.CLIs {
		if got.Found || got.Version != "" {
			t.Errorf("%s = %+v", cli, got)
		}
	}
}

func TestNodeHealthVersionIsBoundedAndPlain(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the helper refuses to run a program as root")
	}
	long := script(t, "echo "+strings.Repeat("1", 100))
	noDigits := script(t, "echo hello")
	control := script(t, "printf '9.9\\033[31m.1\\n'")
	w := healthNode(t, map[cliworker.CLI]string{cliworker.Claude: long, cliworker.Codex: noDigits, cliworker.Grok: control}, nil)
	health, _ := w.NodeHealth()
	if got := health.CLIs[cliworker.Claude]; !got.Found || len(got.Version) != 64 {
		t.Errorf("claude = %+v", got)
	}
	if got := health.CLIs[cliworker.Codex]; !got.Found || got.Version != "" {
		t.Errorf("codex = %+v", got)
	}
	if got := health.CLIs[cliworker.Grok]; !got.Found || got.Version != "9.9[31m.1" {
		t.Errorf("grok = %+v", got)
	}
	health.Version, health.Protocol = "1", 1
	if err := health.Check(); err != nil {
		t.Errorf("a reply the client refuses: %v", err)
	}
}

func TestNodeHealthAHungVersionDoesNotHoldTheReplyOrLeaveAProcess(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the helper refuses to run a program as root")
	}
	pidFile := filepath.Join(t.TempDir(), "pid")
	hung := script(t, "sleep 300 &\necho $! > "+pidFile+"\nwait")
	w := healthNode(t, map[cliworker.CLI]string{cliworker.Claude: hung}, nil)
	began := time.Now()
	health, _ := w.NodeHealth()
	if took := time.Since(began); took > 4*time.Second {
		t.Fatalf("a hung --version held the health reply for %v", took)
	}
	if got := health.CLIs[cliworker.Claude]; !got.Found || got.Version != "" {
		t.Errorf("claude = %+v", got)
	}
	var pid int
	eventually(t, "the probe's child to write its pid", func() bool {
		b, _ := os.ReadFile(pidFile)
		n, err := strconv.Atoi(strings.TrimSpace(string(b)))
		pid = n
		return err == nil
	})
	eventually(t, "the hung probe's child to be gone", func() bool { return !alive(pid) })
}

func TestNodeHealthOutputHeldOpenByAChildIsStillBounded(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the helper refuses to run a program as root")
	}
	pidFile := filepath.Join(t.TempDir(), "pid")
	holder := script(t, "echo 4.5.6\nsleep 300 &\necho $! > "+pidFile+"\nexit 0")
	w := healthNode(t, map[cliworker.CLI]string{cliworker.Claude: holder}, nil)
	began := time.Now()
	health, _ := w.NodeHealth()
	if took := time.Since(began); took > 1500*time.Millisecond {
		t.Fatalf("a child holding the output held the reply for %v", took)
	}
	if got := health.CLIs[cliworker.Claude]; got.Version != "4.5.6" {
		t.Errorf("claude = %+v", got)
	}
	var pid int
	eventually(t, "the probe's child to write its pid", func() bool {
		b, _ := os.ReadFile(pidFile)
		n, err := strconv.Atoi(strings.TrimSpace(string(b)))
		pid = n
		return err == nil
	})
	eventually(t, "the child that outlived the probe to be gone", func() bool { return !alive(pid) })
}

func TestNodeHealthRunsNoProgramWhenTheNodeIsRoot(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("this runs as root, in a container")
	}
	marker := filepath.Join(t.TempDir(), "ran")
	w := healthNode(t, map[cliworker.CLI]string{cliworker.Claude: script(t, "touch "+marker+"\necho 1.0")}, nil)
	health, _ := w.NodeHealth()
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the version probe ran a program as root")
	}
	if got := health.CLIs[cliworker.Claude]; !got.Found || got.Version != "" {
		t.Fatalf("claude = %+v", got)
	}
}

func TestNodeHealthProbesAreCachedAndRefreshedOnceAtATime(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the helper refuses to run a program as root")
	}
	counter := filepath.Join(t.TempDir(), "count")
	counting := script(t, "echo x >> "+counter+"\nsleep 0.3\necho 1.0.0")
	var now atomic.Int64
	now.Store(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixNano())
	w := healthNode(t, map[cliworker.CLI]string{cliworker.Claude: counting}, func(m *cliworker.NodeMode) {
		m.Now = func() time.Time { return time.Unix(0, now.Load()) }
	})
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = w.NodeHealth()
		}()
	}
	wg.Wait()
	runs := func() int {
		b, _ := os.ReadFile(counter)
		return strings.Count(string(b), "x")
	}
	if runs() != 1 {
		t.Fatalf("five parallel calls ran the probe %d times", runs())
	}
	_, _ = w.NodeHealth()
	if runs() != 1 {
		t.Fatalf("a call inside the cache ran the probe again: %d", runs())
	}
	now.Add(int64(61 * time.Second))
	_, _ = w.NodeHealth()
	if runs() != 2 {
		t.Fatalf("a call after the cache expired ran the probe %d times in all", runs())
	}
}

func TestNodeHealthAnUnsuccessfulProbeReportsNoVersion(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the helper refuses to run a program as root")
	}
	failing := script(t, "echo 1.2.3\nexit 1")
	slow := script(t, "echo 1.2.3\nsleep 10")
	w := healthNode(t, map[cliworker.CLI]string{cliworker.Claude: failing, cliworker.Codex: slow}, nil)
	health, _ := w.NodeHealth()
	for _, cli := range []cliworker.CLI{cliworker.Claude, cliworker.Codex} {
		if got := health.CLIs[cli]; !got.Found || got.Version != "" {
			t.Errorf("%s = %+v", cli, got)
		}
	}
}
