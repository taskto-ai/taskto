//go:build unix

package browser

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func attackSite(t *testing.T, own string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	page := func(path, body string) {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprintf(w, "<!doctype html><title>start</title><body>%s</body>", strings.ReplaceAll(body, "OWN", own))
		})
	}
	page("/link", `<a href="http://OWN/link">Go there</a>`)
	page("/form", `<form method="post" action="http://OWN/form"><button>Send</button></form>`)
	page("/window", `<button onclick="window.open('http://OWN/window')">Open it</button>`)
	page("/inside", `<iframe src="http://OWN/frame"></iframe><img src="http://OWN/img">
		<script>
		const done = [];
		const tried = (name) => () => { done.push(name); if (done.length === 4) document.title = 'tried'; };
		fetch('http://OWN/fetch', {mode: 'no-cors', credentials: 'include'}).then(tried('fetch'), tried('fetch'));
		const socket = new WebSocket('ws://OWN/socket');
		socket.onopen = socket.onerror = tried('socket');
		new Worker('/worker.js').onmessage = tried('worker');
		navigator.serviceWorker.addEventListener('message', tried('service worker'));
		navigator.serviceWorker.register('/service.js');
		navigator.serviceWorker.ready.then((r) => r.active.postMessage('go'));
		</script>`)
	mux.HandleFunc("GET /redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://"+own+"/redirect", http.StatusFound)
	})
	script := func(path, body string) {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/javascript")
			fmt.Fprint(w, strings.ReplaceAll(body, "OWN", own))
		})
	}
	script("/worker.js", `const end = () => postMessage('done'); fetch('http://OWN/worker', {mode: 'no-cors'}).then(end, end);`)
	script("/service.js", `self.addEventListener('message', (e) => {
		const end = () => e.source.postMessage('done');
		e.waitUntil(fetch('http://OWN/service-worker', {mode: 'no-cors'}).then(end, end));
	});`)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func waitForTitle(t *testing.T, m *Manager, tab, title string) {
	t.Helper()
	for range 100 {
		for _, open := range do(t, m, 1, Action{Op: OpTabs, Browser: Testing}).Tabs {
			if open.ID == tab && open.Title == title {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("the page never said %q", title)
}

func TestRealChromeNeverReachesTheServerItWorksFor(t *testing.T) {
	m := newRealManager(t, realHost(t, false), Config{})
	own := newHTTPTarget(t, nil)
	port := strconv.Itoa(own.port())
	m.SetOwn(LocalAddresses(port))
	elsewhere := testSite(t).URL
	if tab := do(t, m, 1, Action{Op: OpOpen, Browser: Testing, URL: elsewhere}).Tab; tab.Title != "Home" {
		t.Fatalf("another site: %+v", tab)
	}
	s, err := m.session(t.Context(), acct(1), Testing, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	refused := func(name string, a Action) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		a.Browser = Testing
		if _, err := m.Do(ctx, acct(1), a); !errors.Is(err, ErrOwnServer) {
			t.Errorf("%s: %v, want the server's address refused", name, err)
		}
		if !status(t, m, 1)[Testing].Running {
			t.Fatalf("%s: the browser isn't running, so its refusal proves nothing", name)
		}
	}
	hosts := []string{"127.0.0.1", "localhost", "a.localhost", "[::1]", "[::ffff:127.0.0.1]", "[::ffff:127.0.0.2]"}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, addr := range addrs {
		if prefix, err := netip.ParsePrefix(addr.String()); err == nil && prefix.Addr().Is4() && !prefix.Addr().IsLoopback() {
			hosts = append(hosts, "[::ffff:"+prefix.Addr().String()+"]")
			break
		}
	}
	for _, host := range hosts {
		site := attackSite(t, host+":"+port)
		refused(host+" typed", Action{Op: OpOpen, URL: "http://" + host + ":" + port})
		if _, err := s.inst.do(t.Context(), Action{Op: OpOpen, Browser: Testing, URL: "http://" + host + ":" + port}); err == nil || !strings.Contains(err.Error(), "ERR_NAME_NOT_RESOLVED") {
			t.Errorf("%s in Chromium itself: %v", host, err)
		}
		refused(host+" by a redirect", Action{Op: OpOpen, URL: site.URL + "/redirect"})
		tab := do(t, m, 1, Action{Op: OpOpen, Browser: Testing, URL: site.URL + "/link"}).Tab.ID
		refused(host+" by a redirect in an open tab", Action{Op: OpNavigate, Tab: tab, URL: site.URL + "/redirect"})
		for _, way := range []string{"/link", "/form"} {
			opened := do(t, m, 1, Action{Op: OpOpen, Browser: Testing, URL: site.URL + way})
			seen := do(t, m, 1, Action{Op: OpSnapshot, Browser: Testing, Tab: opened.Tab.ID})
			refused(host+" by "+way, Action{Op: OpClick, Tab: opened.Tab.ID, Ref: "e1"})
			if !strings.Contains(seen.Snapshot, "[e1]") {
				t.Fatalf("nothing to click in %s", seen.Snapshot)
			}
		}
		window := do(t, m, 1, Action{Op: OpOpen, Browser: Testing, URL: site.URL + "/window"})
		do(t, m, 1, Action{Op: OpSnapshot, Browser: Testing, Tab: window.Tab.ID})
		do(t, m, 1, Action{Op: OpClick, Browser: Testing, Tab: window.Tab.ID, Ref: "e1"})
		inside := do(t, m, 1, Action{Op: OpOpen, Browser: Testing, URL: site.URL + "/inside"})
		waitForTitle(t, m, inside.Tab.ID, "tried")
	}
	if got := own.accepted.Load(); got != 0 {
		t.Fatalf("the server got %d connections, for %v", got, own.paths)
	}
	control := newRealManager(t, realHost(t, false), Config{})
	if do(t, control, 1, Action{Op: OpOpen, Browser: Testing, URL: "http://127.0.0.1:" + port}); own.requests() == 0 {
		t.Fatal("a browser that isn't kept from the server doesn't reach it either")
	}
}

func TestRealChromeReportsTheLoginsOfEveryContext(t *testing.T) {
	m := newRealManager(t, realHost(t, false), Config{})
	do(t, m, 1, Action{Op: OpOpen, Browser: Testing, URL: testSite(t).URL})
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	s, err := m.session(ctx, acct(1), Testing, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	call := func(method string, params, out any) {
		t.Helper()
		if err := s.inst.cdp.Call(ctx, "", method, params, out); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
	}
	var other struct {
		ID string `json:"browserContextId"`
	}
	call("Target.createBrowserContext", nil, &other)
	call("Target.createTarget", map[string]any{"url": "about:blank", "browserContextId": other.ID}, nil)
	sign := func(name, value, browserContext string) {
		params := map[string]any{"cookies": []map[string]any{{"name": name, "value": value, "url": "https://tasks.example.com", "secure": true, "path": "/"}}}
		if browserContext != "" {
			params["browserContextId"] = browserContext
		}
		call("Storage.setCookies", params, nil)
	}
	sign("taskto_session", "one", "")
	sign("__Host-taskto_session", "two", other.ID)
	sign("session", "three", "")
	one, _ := LoginOf("taskto_session", "one")
	two, _ := LoginOf("__Host-taskto_session", "two")
	want := []string{one, two}
	slices.Sort(want)
	if got := do(t, m, 1, Action{Op: OpLogins, Browser: Testing}).Logins; !slices.Equal(got, want) {
		t.Fatalf("logins %v, want %v", got, want)
	}
}
