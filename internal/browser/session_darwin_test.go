package browser

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestOnlyAnAquaSessionCountsAsADisplay(t *testing.T) {
	for output, want := range map[string]bool{
		"Aqua\n":           true,
		"Background\n":     false,
		"System\n":         false,
		"LoginWindow\n":    false,
		"":                 false,
		"Aqua":             false,
		"Aqua\nSystem\n":   false,
		" Aqua\n":          false,
		"aqua\n":           false,
		"Aqua extra\n":     false,
		"Aqua\x00\n":       false,
		"Background\nAqua": false,
	} {
		env, err := aquaSessionWith(func() ([]byte, error) { return []byte(output), nil })
		if (err == nil) != want || (err != nil && !errors.Is(err, ErrNoDisplay)) {
			t.Errorf("%q: %v", output, err)
		}
		if want && len(env) != 0 {
			t.Errorf("%q: a macOS session sets no variables, got %v", output, env)
		}
	}
	if _, err := aquaSessionWith(func() ([]byte, error) { return []byte("Aqua\n"), errors.New("exit 1") }); !errors.Is(err, ErrNoDisplay) {
		t.Errorf("a failed launchctl: %v", err)
	}
}

func TestAMacHostShowsWithNoDisplayVariablesAndStartsChromeWithNone(t *testing.T) {
	h := &DesktopHost{Display: func() ([]string, error) { return []string{}, nil }}
	if !h.CanShow() {
		t.Fatal("a signed-in macOS session was refused")
	}
	env, err := h.displayEnv()
	if err != nil || len(env) != 0 {
		t.Fatalf("env %v, err %v", env, err)
	}
	argv, chromeEnv := DesktopCommand(DesktopPaths(t.TempDir()), Personal, "/chrome", "/usr/bin", env, nil)
	for _, kv := range chromeEnv {
		if strings.HasPrefix(kv, "DISPLAY=") || strings.HasPrefix(kv, "WAYLAND_DISPLAY=") || strings.HasPrefix(kv, "XAUTHORITY=") {
			t.Errorf("a display variable reached Chrome: %q", kv)
		}
	}
	if argv[0] != "/chrome" {
		t.Errorf("argv %q", argv)
	}
}

func TestChromeOnAMacUsesAMockKeychainSoNoKeychainPromptBlocksTheBrowser(t *testing.T) {
	for _, kind := range []Kind{Personal, Testing} {
		argv, _ := DesktopCommand(DesktopPaths(t.TempDir()), kind, "/chrome", "/usr/bin", nil, nil)
		if !slices.Contains(argv, "--use-mock-keychain") {
			t.Errorf("%s: %q", kind, argv)
		}
	}
}

func TestThisMacsSessionIsReadByLaunchctl(t *testing.T) {
	env, err := AquaSession()
	if err != nil {
		t.Skipf("this process is not in a signed-in macOS session: %v", err)
	}
	if len(env) != 0 {
		t.Fatalf("env %v", env)
	}
}

func TestAVisibleChromeStartsOverItsPipeBehindTheFilterAndLoadsAPage(t *testing.T) {
	if _, err := AquaSession(); err != nil {
		t.Skipf("no signed-in macOS session: %v", err)
	}
	chrome, err := FindChrome("", "")
	if err != nil {
		t.Skipf("no Chrome on this Mac: %v", err)
	}
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `<!doctype html><title>taskto visible</title><body><h1 id="x">hello from the filter</h1></body>`)
	}))
	defer page.Close()
	port := page.Listener.Addr().(*net.TCPAddr).Port
	host := &DesktopHost{State: shortState(t), Chrome: chrome, Display: AquaSession, Filtered: true}
	m := NewManager(Config{Host: host, Filter: &FilterConfig{AllowLAN: true, ports: []int{port}}, Tick: time.Hour, StopGrace: 3 * time.Second})
	defer m.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	if err := m.Start(ctx, acct(1), Personal); err != nil {
		t.Fatalf("a visible Chrome did not start: %v", err)
	}
	res, err := m.Do(ctx, acct(1), Action{Op: OpOpen, Browser: Personal, URL: page.URL})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if res.Tab == nil {
		t.Fatalf("no tab: %+v", res)
	}
	snap, err := m.Do(ctx, acct(1), Action{Op: OpSnapshot, Browser: Personal, Tab: res.Tab.ID})
	if err != nil || !strings.Contains(snap.Snapshot, "hello from the filter") {
		t.Fatalf("snapshot %q, err %v", snap.Snapshot, err)
	}
}
