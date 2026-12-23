package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/privcheck"
)

func browserCall(t *testing.T, cc *http.ClientConn, method, path, body string, headers map[string]string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, "http://node"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := cc.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(data)
}

func browserSession(t *testing.T, browserOn bool) (*windowsSession, *http.ClientConn) {
	t.Helper()
	s, cc, _ := browserSessionWith(t, browserOn, func() error { return privcheck.Ordinary(windows.GetCurrentProcessToken()) })
	return s, cc
}

func browserSessionWith(t *testing.T, browserOn bool, allowed func() error) (*windowsSession, *http.ClientConn, *gateHarness) {
	t.Helper()
	s := testWindowsSession(t)
	s.browser = browserOn
	s.allowed = allowed
	h := sessionHarness(t, s)
	return s, h2Client(t, h.tunnel(1)), h
}

func TestWindowsNodeBrowserEndsWithARevokedComputerWhileTheLocalConnectionStaysOpen(t *testing.T) {
	if os.Getenv("TASKTO_CHROME_TEST") == "" {
		t.Skip("requires installed Chrome")
	}
	if !runFilteredNode(t) {
		return
	}
	s, cc, h := browserSessionWith(t, true, func() error { return privcheck.Ordinary(windows.GetCurrentProcessToken()) })
	paired := map[string]string{IdentityHeader: testAccount.Identity}
	if status, body := browserCall(t, cc, http.MethodPost, "/browser/users/7/start", `{"browser":"testing"}`, paired); status != http.StatusNoContent {
		t.Fatalf("start: %d %s", status, body)
	}
	root := filepath.Join(filepath.Dir(s.dir), "browser")
	if profiles, _ := filepath.Glob(filepath.Join(root, "test-*")); len(profiles) != 1 {
		t.Fatalf("the testing profile: %v", profiles)
	}
	h.send(frameStop, stopRevoked, nil)
	awaitGate(t, "Chrome to end with the revoked computer", func() bool {
		left, _ := filepath.Glob(filepath.Join(root, "test-*"))
		return len(left) == 0
	})
}

func TestWindowsNodeBrowserEndsTheSessionWhenThePrivilegeCheckFailsAfterSetup(t *testing.T) {
	if !runFilteredNode(t) {
		return
	}
	var refuse atomic.Bool
	_, cc, _ := browserSessionWith(t, true, func() error {
		if refuse.Load() {
			return privcheck.ErrSilentElevation
		}
		return nil
	})
	paired := map[string]string{IdentityHeader: testAccount.Identity}
	if status, _ := browserCall(t, cc, http.MethodGet, "/browser/users/7", "", paired); status != http.StatusOK {
		t.Fatalf("before the policy changed: %d", status)
	}
	refuse.Store(true)
	probe := func(path string) (int, bool) {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://node"+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set(IdentityHeader, testAccount.Identity)
		resp, err := cc.RoundTrip(req)
		if err != nil {
			return 0, false
		}
		_ = resp.Body.Close()
		return resp.StatusCode, true
	}
	if status, answered := probe("/browser/users/7"); answered && status != http.StatusNotFound {
		t.Fatalf("after the policy changed: %d", status)
	}
	awaitGate(t, "the session to end", func() bool {
		_, answered := probe("/health")
		return !answered
	})
}

func TestWindowsNodeBrowserRoutesAreMountedOnlyWhenTheSessionHasTheBrowser(t *testing.T) {
	if !runFilteredNode(t) {
		return
	}
	paired := map[string]string{IdentityHeader: testAccount.Identity}
	for _, on := range []bool{false, true} {
		_, cc := browserSession(t, on)
		status, body := browserCall(t, cc, http.MethodGet, "/browser/users/7", "", paired)
		if on && (status != http.StatusOK || !strings.Contains(body, `"testing"`)) {
			t.Fatalf("browser on: %d %s", status, body)
		}
		if !on && status != http.StatusNotFound {
			t.Fatalf("browser off: %d %s", status, body)
		}
		if status, _ := browserCall(t, cc, http.MethodGet, "/health", "", paired); status != http.StatusOK {
			t.Fatalf("health with the browser %v: %d", on, status)
		}
	}
}

func TestWindowsNodeBrowserRoutesRefuseEveryoneButThePairedAccount(t *testing.T) {
	if !runFilteredNode(t) {
		return
	}
	_, cc := browserSession(t, true)
	paired := map[string]string{IdentityHeader: testAccount.Identity}
	wrong := map[string]string{IdentityHeader: strings.Repeat("1", 32)}
	for _, tc := range []struct {
		method, path string
		headers      map[string]string
	}{
		{http.MethodGet, "/browser/users/7", nil},
		{http.MethodGet, "/browser/users/7", wrong},
		{http.MethodGet, "/browser/users/8", paired},
		{http.MethodPost, "/browser/users/7/start", wrong},
		{http.MethodPost, "/browser/users/8/stop", paired},
		{http.MethodPost, "/browser/users/7/do", nil},
		{http.MethodGet, "/browser/users/7/live", paired},
		{http.MethodPost, "/browser/users/7/forget", paired},
		{http.MethodGet, "/browser/../health", paired},
	} {
		status, _ := browserCall(t, cc, tc.method, tc.path, `{"browser":"testing"}`, tc.headers)
		if status != http.StatusNotFound && status != http.StatusMethodNotAllowed {
			t.Errorf("%s %s: %d", tc.method, tc.path, status)
		}
	}
}

func TestWindowsNodeBrowserEndToEndWithARealChrome(t *testing.T) {
	if os.Getenv("TASKTO_CHROME_TEST") == "" {
		t.Skip("requires installed Chrome")
	}
	if !runFilteredNode(t) {
		return
	}
	s, cc := browserSession(t, true)
	paired := map[string]string{IdentityHeader: testAccount.Identity}
	call := func(method, path, body string) (int, string) {
		return browserCall(t, cc, method, path, body, paired)
	}
	status, body := call(http.MethodGet, "/browser/users/7", "")
	var states map[string]struct {
		Available bool
		Live      bool
	}
	if status != http.StatusOK || json.Unmarshal([]byte(body), &states) != nil || !states["testing"].Available {
		t.Fatalf("status: %d %s", status, body)
	}
	if status, body := call(http.MethodPost, "/browser/users/7/start", `{"browser":"testing"}`); status != http.StatusNoContent {
		t.Fatalf("start: %d %s", status, body)
	}
	root := filepath.Join(filepath.Dir(s.dir), "browser")
	if err := s.policy.CheckDir(root); err != nil {
		t.Fatalf("the browser's folder is not private: %v", err)
	}
	profiles, err := filepath.Glob(filepath.Join(root, "test-*"))
	if err != nil || len(profiles) != 1 {
		t.Fatalf("the testing profile: %v %v", profiles, err)
	}
	for _, dir := range []string{profiles[0], filepath.Join(profiles[0], "tmp"), filepath.Join(profiles[0], "downloads", "testing")} {
		if err := s.policy.CheckDir(dir); err != nil {
			t.Errorf("%s is not private: %v", dir, err)
		}
	}
	var hits atomic.Int32
	private := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer private.Close()
	open, err := json.Marshal(browser.Action{Op: browser.OpOpen, Browser: browser.Testing, URL: private.URL})
	if err != nil {
		t.Fatal(err)
	}
	call(http.MethodPost, "/browser/users/7/do", string(open))
	if hits.Load() != 0 {
		t.Fatal("a page on a private address was fetched through the node's browser")
	}
	tabs, err := json.Marshal(browser.Action{Op: browser.OpTabs, Browser: browser.Testing})
	if err != nil {
		t.Fatal(err)
	}
	if status, body := call(http.MethodPost, "/browser/users/7/do", string(tabs)); status != http.StatusOK {
		t.Fatalf("tabs: %d %s", status, body)
	}
	if status, body := call(http.MethodPost, "/browser/users/7/stop", `{"browser":"testing"}`); status != http.StatusNoContent {
		t.Fatalf("stop: %d %s", status, body)
	}
	if left, _ := filepath.Glob(filepath.Join(root, "test-*")); len(left) != 0 {
		t.Fatalf("the testing profile remains: %v", left)
	}
	widenToEveryone(t, root)
	if status, _ := call(http.MethodPost, "/browser/users/7/start", `{"browser":"testing"}`); status == http.StatusNoContent {
		t.Fatal("Chrome started on a profile folder that everyone can write")
	}
	if hits.Load() != 0 {
		t.Fatal("a page on a private address was fetched")
	}
}

func TestWindowsNodeBrowserIsRefusedWhenThePrivilegeCheckFails(t *testing.T) {
	s := testWindowsSession(t)
	s.browser = true
	s.allowed = func() error { return privcheck.ErrToken }
	gate, node := net.Pipe()
	defer gate.Close()
	done := make(chan error, 1)
	go func() { done <- s.serve(t.Context(), node, "unknown") }()
	if _, err := gate.Write(encodePinFrame(testAccount, testMark)); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, privcheck.ErrToken) {
			t.Fatalf("the session ended with %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the session served a browser the privilege check refused")
	}
}
