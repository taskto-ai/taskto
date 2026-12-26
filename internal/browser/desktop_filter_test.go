//go:build unix

package browser

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

type listeningHost struct {
	*DesktopHost
	t *testing.T
}

func (h *listeningHost) Start(a cliowner.Account, spec ProcSpec, extra []*os.File) (*exec.Cmd, error) {
	if addr := proxyOf(spec.NetFlags); addr == "" || !accepts(addr) {
		h.t.Errorf("the filter is not listening when %s is about to start: %q", spec.Kind, spec.NetFlags)
	}
	return h.DesktopHost.Start(a, spec, extra)
}

func filteredFixture(t *testing.T) (*DesktopHost, *Manager) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h := &DesktopHost{State: shortState(t), Chrome: exe, Display: fakeDisplay, Filtered: true}
	m := NewManager(Config{Host: &listeningHost{DesktopHost: h, t: t}, Filter: &FilterConfig{}, Tick: time.Hour, StopGrace: time.Second})
	t.Cleanup(m.Close)
	return h, m
}

func filterAddressOf(t *testing.T, h *DesktopHost, kind Kind) string {
	t.Helper()
	r := readLaunch(t, h, kind)
	addr := proxyOf(r.Argv)
	if addr == "" {
		t.Fatalf("no proxy in %q", r.Argv)
	}
	return addr
}

func accepts(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func methodsOf(t *testing.T, h *DesktopHost) []string {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(DesktopPaths(h.State).Root, "methods.log"))
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		if method, _, _ := strings.Cut(line, " "); method != "" {
			out = append(out, method)
		}
	}
	return out
}

func TestDesktopManagerStartsTheFilterBeforeChromeAndGuardsItBeforeUse(t *testing.T) {
	for _, kind := range []Kind{Personal, Testing} {
		t.Run(string(kind), func(t *testing.T) {
			h, m := filteredFixture(t)
			if err := m.Start(context.Background(), acct(1), kind); err != nil {
				t.Fatal(err)
			}
			r := readLaunch(t, h, kind)
			flags := r.Argv[len(r.Argv)-5 : len(r.Argv)-1]
			if !ClosedNetFlags(flags) || r.Argv[len(r.Argv)-1] != "about:blank" {
				t.Errorf("argv %q", r.Argv)
			}
			methods := methodsOf(t, h)
			version := slices.Index(methods, "Browser.getVersion")
			attach := slices.Index(methods, "Target.setAutoAttach")
			warm := slices.Index(methods, "Page.navigate")
			downloads := slices.Index(methods, "Browser.setDownloadBehavior")
			if version < 0 || attach < version || warm < attach || downloads < warm {
				t.Errorf("order %v", methods)
			}
		})
	}
}

func TestFilteredHostRefusesOtherFlags(t *testing.T) {
	h, _ := filteredFixture(t)
	good := []string{"--proxy-server=http://127.0.0.1:4000", netFlagLoopbackProxied, netFlagWebRTC, netFlagResolver}
	for name, flags := range map[string][]string{
		"none":               nil,
		"a fifth":            append(slices.Clone(good), "--no-sandbox"),
		"three":              good[:3],
		"another proxy":      {"--proxy-server=http://10.0.0.1:4000", good[1], good[2], good[3]},
		"a path, not a port": {"--proxy-server=http://127.0.0.1:4000/x", good[1], good[2], good[3]},
		"no loopback":        {good[0], "--proxy-bypass-list=*", good[2], good[3]},
		"a changed policy":   {good[0], good[1], "--webrtc-ip-handling-policy=default", good[3]},
		"a changed rule":     {good[0], good[1], good[2], "--host-resolver-rules=MAP * 1.2.3.4"},
		"out of order":       {good[1], good[0], good[2], good[3]},
	} {
		for _, kind := range []Kind{Personal, Testing} {
			if _, err := h.Start(acct(1), ProcSpec{Program: Chromium, Kind: kind, NetFlags: flags}, nil); !errors.Is(err, ErrUnfiltered) {
				t.Errorf("%s %s: %v", name, kind, err)
			}
		}
	}
	root := DesktopPaths(h.State).Root
	if fileExists(filepath.Join(root, "launch-profile.json")) || fileExists(filepath.Join(root, "launch-testing.json")) {
		t.Error("Chrome was launched")
	}
}

func TestDesktopManagerFailsTheStartWhenTheGuardFailsAndLeavesNothing(t *testing.T) {
	for _, failing := range []string{"Target.setAutoAttach", "Target.createTarget", "Browser.setDownloadBehavior"} {
		t.Run(failing, func(t *testing.T) {
			h, m := filteredFixture(t)
			root := DesktopPaths(h.State).Root
			if err := os.MkdirAll(root, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "guard-fails"), []byte(failing), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := m.Start(context.Background(), acct(1), Personal); err == nil {
				t.Fatal("the start succeeded")
			}
			r := readLaunch(t, h, Personal)
			addr := proxyOf(r.Argv)
			eventually(t, "the filter to close", func() bool { return !accepts(addr) })
			eventually(t, "Chrome to end", func() bool { return processGone(r.Pid) })
			if st, _ := m.Status(context.Background(), acct(1)); st[Personal].Running {
				t.Error("the browser is still listed as running")
			}
		})
	}
}

func TestDesktopManagerEndsAStartWhoseGuardIsNeverAnswered(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h := &DesktopHost{State: shortState(t), Chrome: exe, Display: fakeDisplay, Filtered: true}
	m := NewManager(Config{Host: h, Filter: &FilterConfig{}, Tick: time.Hour, StopGrace: time.Second, StartTimeout: 2 * time.Second})
	t.Cleanup(m.Close)
	root := DesktopPaths(h.State).Root
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "guard-silent"), []byte("Fetch.enable"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), m.startBudget()+10*time.Second)
	defer cancel()
	if err := m.Start(ctx, acct(1), Personal); !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
		t.Fatalf("a start nobody answered: %v", err)
	}
	r := readLaunch(t, h, Personal)
	eventually(t, "the filter to close", func() bool { return !accepts(proxyOf(r.Argv)) })
	eventually(t, "Chrome to end", func() bool { return processGone(r.Pid) })
	if methods := methodsOf(t, h); slices.Contains(methods, "Page.navigate") {
		t.Errorf("a page was opened in a browser that was never guarded: %v", methods)
	}
}

func TestARetryRightAfterAFailedStartFindsTheEarlierFilterAndChromeGone(t *testing.T) {
	for _, failing := range []string{"Target.setAutoAttach", "Browser.setDownloadBehavior"} {
		t.Run(failing, func(t *testing.T) {
			h, m := filteredFixture(t)
			setSeam(t, &failedStartRegistered, func() { time.Sleep(100 * time.Millisecond) })
			root := DesktopPaths(h.State).Root
			if err := os.MkdirAll(root, 0o700); err != nil {
				t.Fatal(err)
			}
			marker := filepath.Join(root, "guard-fails")
			if err := os.WriteFile(marker, []byte(failing), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := m.Start(context.Background(), acct(1), Personal); err == nil {
				t.Fatal("the start succeeded")
			}
			first := readLaunch(t, h, Personal)
			firstAddr := proxyOf(first.Argv)
			if err := os.Remove(marker); err != nil {
				t.Fatal(err)
			}
			if err := m.Start(context.Background(), acct(1), Personal); err != nil {
				t.Fatalf("the retry: %v", err)
			}
			if accepts(firstAddr) || !processGone(first.Pid) {
				t.Error("the retry succeeded while the failed start's filter or Chrome was still there")
			}
			if filterAddressOf(t, h, Personal) == firstAddr {
				t.Error("the retry reused the failed start's filter")
			}
		})
	}
}

func TestDesktopManagerClosesTheFilterWithTheBrowser(t *testing.T) {
	for name, end := range map[string]func(t *testing.T, m *Manager, r launchReport){
		"stop": func(t *testing.T, m *Manager, _ launchReport) {
			if err := m.Stop(context.Background(), acct(1), Personal); err != nil {
				t.Fatal(err)
			}
		},
		"idle": func(_ *testing.T, m *Manager, _ launchReport) { m.sweep(m.now().Add(24 * time.Hour)) },
		"chrome exits": func(t *testing.T, _ *Manager, r launchReport) {
			if err := syscall.Kill(r.Pid, syscall.SIGKILL); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, m := filteredFixture(t)
			if err := m.Start(context.Background(), acct(1), Personal); err != nil {
				t.Fatal(err)
			}
			r := readLaunch(t, h, Personal)
			addr := proxyOf(r.Argv)
			if !accepts(addr) {
				t.Fatal("the filter is not listening")
			}
			end(t, m, r)
			eventually(t, "the filter to close", func() bool { return !accepts(addr) })
			eventually(t, "the session to end", func() bool {
				st, _ := m.Status(context.Background(), acct(1))
				return !st[Personal].Running
			})
			if err := m.Start(context.Background(), acct(1), Personal); err != nil {
				t.Fatal(err)
			}
			if !accepts(filterAddressOf(t, h, Personal)) {
				t.Error("the next start has no filter")
			}
		})
	}
}

func TestEachKindHasItsOwnFilter(t *testing.T) {
	h, m := filteredFixture(t)
	for _, kind := range []Kind{Personal, Testing} {
		if err := m.Start(context.Background(), acct(1), kind); err != nil {
			t.Fatal(err)
		}
	}
	personal, testing := filterAddressOf(t, h, Personal), filterAddressOf(t, h, Testing)
	if personal == testing {
		t.Fatal("one filter for both")
	}
	if err := m.Stop(context.Background(), acct(1), Testing); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the testing filter to close", func() bool { return !accepts(testing) })
	if !accepts(personal) {
		t.Error("stopping the testing browser closed the personal filter")
	}
}

func TestADamagedRecordLaunchesNothingBehindAFilter(t *testing.T) {
	h, m := filteredFixture(t)
	root := DesktopPaths(h.State).Root
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "personal.pid"), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(context.Background(), acct(1), Personal); err == nil {
		t.Fatal("the start succeeded")
	}
	if fileExists(filepath.Join(root, "launch-profile.json")) {
		t.Error("Chrome ran")
	}
}

func TestAChromeSignatureCheckSlowerThanTheStartTimeoutStillStartsChrome(t *testing.T) {
	savedSignature, savedAllowance := chromeSignature, chromeVerifyAllowance
	t.Cleanup(func() { chromeSignature, chromeVerifyAllowance = savedSignature, savedAllowance })
	chromeSignature = func(string) error {
		time.Sleep(700 * time.Millisecond)
		return nil
	}
	chromeVerifyAllowance = 10 * time.Second
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h := &DesktopHost{State: shortState(t), Chrome: exe, Display: fakeDisplay, Filtered: true}
	m := NewManager(Config{Host: &listeningHost{DesktopHost: h, t: t}, Filter: &FilterConfig{}, Tick: time.Hour, StopGrace: time.Second, StartTimeout: 300 * time.Millisecond})
	t.Cleanup(m.Close)
	if err := m.Start(context.Background(), acct(1), Testing); err != nil {
		t.Fatalf("Chrome did not start behind a slow signature check: %v", err)
	}
}
