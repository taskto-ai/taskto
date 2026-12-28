//go:build unix

package cliaccounts

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/cliworker"
)

type nodeCall struct {
	method, path, query string
	header              http.Header
	body                []byte
}

func (c nodeCall) values() url.Values {
	v, _ := url.ParseQuery(c.query)
	return v
}

func (c nodeCall) slotOnly() string {
	v := c.values()
	v.Del("attempt")
	return v.Encode()
}

type fakeComputer struct {
	t        *testing.T
	srv      *httptest.Server
	mu       sync.Mutex
	calls    []nodeCall
	state    cliworker.LoginState
	url      string
	claimed  bool
	found    map[cliworker.CLI]bool
	loggedIn bool
	override func(nodeCall) (int, string, bool)
}

func newFakeComputer(t *testing.T) *fakeComputer {
	t.Helper()
	c := &fakeComputer{t: t, state: cliworker.LoginWaiting, url: "https://claude.ai/login", found: map[cliworker.CLI]bool{cliworker.Claude: true, cliworker.Codex: true}, loggedIn: true}
	c.srv = httptest.NewServer(http.HandlerFunc(c.serve))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *fakeComputer) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	call := nodeCall{method: r.Method, path: r.URL.Path, query: r.URL.RawQuery, header: r.Header.Clone(), body: body}
	c.mu.Lock()
	c.calls = append(c.calls, call)
	override := c.override
	c.mu.Unlock()
	status, out := 0, ""
	if override != nil {
		if s, o, ok := override(call); ok {
			status, out = s, o
		}
	}
	if status == 0 {
		status, out = c.reply(call)
	}
	if strings.HasPrefix(out, "REDIRECT ") {
		http.Redirect(w, r, strings.TrimPrefix(out, "REDIRECT "), http.StatusFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(out))
}

func (c *fakeComputer) loginJSON(cli cliworker.CLI, slot cliworker.Slot, state cliworker.LoginState) string {
	info := cliworker.LoginInfo{CLI: cli, Slot: slot, State: state, URL: c.url, URLTrusted: c.claimed, NeedsCode: cli == cliworker.Claude, StartedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	b, _ := json.Marshal(info)
	return string(b)
}

func (c *fakeComputer) reply(call nodeCall) (int, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	parts := strings.Split(call.path, "/")
	switch {
	case call.method == http.MethodGet && call.path == "/health":
		clis := map[string]any{}
		for cli, ok := range c.found {
			clis[string(cli)] = map[string]any{"found": ok, "version": "1"}
		}
		b, _ := json.Marshal(map[string]any{"version": "v1", "protocol": 1, "os": "linux", "arch": "amd64", "boot": "boot1", "clis": clis, "allow_unprompted": false})
		return 200, string(b)
	case call.method == http.MethodPost && call.path == "/logins":
		var req cliworker.NodeLoginRequest
		_ = json.Unmarshal(call.body, &req)
		return 200, c.loginJSON(req.CLI, req.Slot, cliworker.LoginWaiting)
	case call.method == http.MethodGet && strings.HasPrefix(call.path, "/logins/"):
		slot := call.values().Get("slot")
		return 200, c.loginJSON(cliworker.CLI(parts[3]), cliworker.Slot(slot), c.state)
	case call.method == http.MethodPost && strings.HasSuffix(call.path, "/code"), call.method == http.MethodDelete:
		return 204, ""
	case call.method == http.MethodGet && strings.HasPrefix(call.path, "/status/"):
		return 200, fmt.Sprintf(`{"logged_in":%v,"method":"claude.ai"}`, c.loggedIn)
	}
	return 404, `{"error":"no","code":"not_found"}`
}

func (c *fakeComputer) setState(s cliworker.LoginState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.state = s
}

func (c *fakeComputer) signedIn(yes bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loggedIn = yes
}

func (c *fakeComputer) count(method, prefix string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, call := range c.calls {
		if (method == "" || call.method == method) && strings.HasPrefix(call.path, prefix) {
			n++
		}
	}
	return n
}

func (c *fakeComputer) all() []nodeCall {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]nodeCall(nil), c.calls...)
}

func (c *fakeComputer) remote() *cliworker.Remote {
	addr := c.srv.Listener.Addr().String()
	return cliworker.NewRemoteWith(&http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
		},
	}})
}

type fakeLink struct {
	mu      sync.Mutex
	remotes map[int64]*cliworker.Remote
	resolve func()
	limited atomic.Bool
}

func (f *fakeLink) AsksAlways(int64) bool { return f.limited.Load() }

func (f *fakeLink) Online(node int64) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.remotes[node] != nil
}

func (f *fakeLink) Remote(_, node int64) (*cliworker.Remote, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.resolve != nil {
		f.resolve()
	}
	if r := f.remotes[node]; r != nil {
		return r, nil
	}
	return nil, ErrNodeOffline
}

func (f *fakeLink) set(node int64, r *cliworker.Remote) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.remotes[node] = r
}

func (e *turnEnv) link() *fakeLink {
	if l, ok := e.svc.nodes.(*fakeLink); ok {
		return l
	}
	l := &fakeLink{remotes: map[int64]*cliworker.Remote{}}
	e.svc.SetNodes(l)
	return l
}

func (e *turnEnv) computer(user int64) (*fakeComputer, int64) {
	e.t.Helper()
	c := newFakeComputer(e.t)
	node := e.addNode(user, e.ws, "Laptop")
	e.link().set(node, c.remote())
	return c, node
}

func (e *turnEnv) identity(user int64) string {
	e.t.Helper()
	var id string
	if err := e.db.QueryRow(`SELECT cli_identity FROM users WHERE id = ?`, user).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (c *client) raw(method, path, body string) *httptest.ResponseRecorder {
	c.e.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.AddCookie(c.cookie)
	rec := httptest.NewRecorder()
	c.e.h.ServeHTTP(rec, r)
	return rec
}

func (e *turnEnv) startOn(c *client, handle string, node int64) *httptest.ResponseRecorder {
	return c.do(http.MethodPost, base+"/"+handle+"/login", map[string]any{"node_id": node})
}

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func (e *turnEnv) clock() *testClock {
	c := &testClock{t: time.Now()}
	e.svc.clock = c.now
	return c
}

func (e *turnEnv) quiet() {
	e.svc.poll = time.Hour
}

func TestNodeLoginOnlyOnTheCallersOwnLiveComputer(t *testing.T) {
	e := newTurnEnv(t)
	c, own := e.computer(e.owner.id)
	foreign := e.addNode(e.other.id, e.ws, "theirs")
	unconfirmed := e.addNode(e.owner.id, e.ws, "unconfirmed")
	removed := e.addNode(e.owner.id, e.ws, "removed")
	ungranted := e.addNode(e.owner.id, 0, "ungranted")
	stale := e.addNode(e.owner.id, e.ws, "stale identity")
	for _, id := range []int64{foreign, unconfirmed, removed, ungranted, stale} {
		e.link().set(id, c.remote())
	}
	for query, args := range map[string][]any{
		`UPDATE nodes SET confirmed_at = NULL WHERE id = ?`:       {unconfirmed},
		`UPDATE nodes SET removed_at = 5 WHERE id = ?`:            {removed},
		`UPDATE nodes SET identity = 'someone-else' WHERE id = ?`: {stale},
	} {
		if _, err := e.db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	for name, id := range map[string]int64{
		"another person's computer": foreign, "an unconfirmed computer": unconfirmed, "a removed computer": removed,
		"a computer with no workspace": ungranted, "a computer with another identity": stale, "an unknown computer": 9999, "zero": 0, "negative": -3,
	} {
		t.Run(name, func(t *testing.T) {
			rec := e.startOn(e.owner, "claude", id)
			expect(t, rec, http.StatusNotFound)
			if got := errorCode(t, rec); got != string(apierr.CodeNotFound) {
				t.Fatalf("code = %s", got)
			}
			if n := len(c.all()); n != 0 {
				t.Fatalf("%d requests reached a computer", n)
			}
			if e.hasRow(e.owner.id, cliworker.Claude, 1) || e.svc.pinnedNode(e.owner.id, ref{cli: cliworker.Claude}) != 0 {
				t.Fatal("a refused request left a row or a pin")
			}
		})
	}
	rec := e.startOn(e.other, "claude", own)
	expect(t, rec, http.StatusNotFound)
	if n := len(c.all()); n != 0 {
		t.Fatalf("another person's request reached the owner's computer: %d", n)
	}
	expect(t, e.startOn(e.owner, "claude", own), http.StatusOK)
}

func TestANodeNamedByAnotherPersonIsNotFoundEvenForAnExistingAccount(t *testing.T) {
	e := newTurnEnv(t)
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	foreign := e.addNode(e.other.id, e.ws, "theirs")
	rec := e.startOn(e.owner, "claude", foreign)
	expect(t, rec, http.StatusNotFound)
	if got := errorCode(t, rec); got != string(apierr.CodeNotFound) {
		t.Fatalf("code = %s", got)
	}
}

func TestAListedLoginIsAskedOfTheComputerOnlyWhileRecent(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	c, node := e.computer(e.owner.id)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	expect(t, e.owner.do(http.MethodPost, base+"/claude/login", nil), http.StatusOK)
	e.owner.account(cliworker.Claude)
	if c.count(http.MethodGet, "/logins/") == 0 {
		t.Fatal("a recent login was not shown")
	}
	e.svc.mu.Lock()
	e.svc.started[watchKey{e.owner.id, ref{cli: cliworker.Claude}}] = time.Now().Add(-2 * recentLogin)
	e.svc.mu.Unlock()
	asked := c.count(http.MethodGet, "/logins/")
	e.owner.account(cliworker.Claude)
	if c.count(http.MethodGet, "/logins/") != asked {
		t.Fatal("an old login was asked of the computer by the list")
	}
}

func TestNodeLoginRoutesAreTheCallersOwn(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	c, node := e.computer(e.owner.id)
	expect(t, e.startOn(e.owner, "claude-2", node), http.StatusOK)
	before := len(c.all())
	if before == 0 {
		t.Fatal("the owner's start did not reach the computer")
	}
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"poll":   e.other.do(http.MethodGet, base+"/claude-2/login", nil),
		"code":   e.other.do(http.MethodPost, base+"/claude-2/login/code", map[string]string{"code": "x"}),
		"cancel": e.other.do(http.MethodDelete, base+"/claude-2/login", nil),
		"check":  e.other.do(http.MethodPost, base+"/claude-2/check", nil),
	} {
		if rec.Code == http.StatusOK && name == "poll" {
			t.Fatalf("%s: another person saw the owner's login", name)
		}
	}
	if n := len(c.all()); n != before {
		t.Fatalf("another person's routes reached the owner's computer: %d requests", n-before)
	}
	if e.svc.pinnedNode(e.other.id, ref{cli: cliworker.Claude, slot: "2"}) != 0 {
		t.Fatal("another person has a pin")
	}
	for _, call := range c.all() {
		if call.path != "/health" && call.header.Get(identityHeaderName) != e.identity(e.owner.id) {
			t.Fatalf("a request carried another identity: %q", call.header.Get(identityHeaderName))
		}
	}
}

const identityHeaderName = "X-Taskto-Identity"

func TestNodeLoginSendsOnlyTheContract(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	h := e.hooked()
	c, node := e.computer(e.owner.id)
	expect(t, e.startOn(e.owner, "claude-2", node), http.StatusOK)
	expect(t, e.owner.do(http.MethodGet, base+"/claude-2/login", nil), http.StatusOK)
	if e.hasRow(e.owner.id, cliworker.Claude, 2) {
		t.Fatal("a sign-in that is still waiting made a row")
	}
	expect(t, e.owner.do(http.MethodPost, base+"/claude-2/login/code", map[string]string{"code": "abc"}), http.StatusAccepted)
	c.setState(cliworker.LoginConnected)
	expect(t, e.owner.do(http.MethodGet, base+"/claude-2/login", nil), http.StatusOK)
	c.signedIn(false)
	expect(t, e.owner.do(http.MethodPost, base+"/claude-2/check", nil), http.StatusOK)
	expect(t, e.owner.do(http.MethodDelete, base+"/claude-2/login", nil), http.StatusNoContent)
	user := fmt.Sprint(e.owner.id)
	seen := map[string]bool{}
	for _, call := range c.all() {
		seen[call.method+" "+call.path+"?"+call.slotOnly()] = true
		for name := range call.header {
			if strings.HasPrefix(name, "X-Taskto-") && name != identityHeaderName {
				t.Fatalf("a header beyond the contract: %s", name)
			}
		}
		if call.path != "/health" && call.header.Get(identityHeaderName) != e.identity(e.owner.id) {
			t.Fatalf("identity = %q", call.header.Get(identityHeaderName))
		}
		switch call.path {
		case "/logins":
			var req cliworker.NodeLoginRequest
			if err := cliworker.DecodeStrict(strings.NewReader(string(call.body)), 1<<10, &req); err != nil || req.CLI != cliworker.Claude || req.Slot != "2" || fmt.Sprint(req.User) != user {
				t.Fatalf("start body = %s (%v)", call.body, err)
			}
		case "/logins/" + user + "/claude":
			if call.slotOnly() != "slot=2" || len(call.body) != 0 {
				t.Fatalf("%s %s?%s %s", call.method, call.path, call.query, call.body)
			}
		case "/logins/" + user + "/claude/code":
			var req cliworker.NodeLoginCode
			if err := cliworker.DecodeStrict(strings.NewReader(string(call.body)), 1<<10, &req); err != nil || req.Code != "abc" || call.slotOnly() != "slot=2" {
				t.Fatalf("code body = %s (%v)", call.body, err)
			}
		case "/status/" + user + "/claude", "/health":
		default:
			t.Fatalf("a request outside the contract: %s %s", call.method, call.path)
		}
	}
	for _, want := range []string{"POST /logins?", "GET /logins/" + user + "/claude?slot=2", "POST /logins/" + user + "/claude/code?slot=2",
		"GET /status/" + user + "/claude?slot=2", "DELETE /logins/" + user + "/claude?slot=2"} {
		if !seen[want] {
			t.Fatalf("no request %q in %v", want, seen)
		}
	}
	if h.calls.Load() != 0 {
		t.Fatalf("the server's worker was asked %d times", h.calls.Load())
	}
}

func TestNodeLoginNeverCallsTheServersWorker(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	h := e.hooked()
	h.unavailable = true
	e.svc.mode = Local
	c, node := e.computer(e.owner.id)
	rec := e.startOn(e.owner, "claude", node)
	expect(t, rec, http.StatusOK)
	c.setState(cliworker.LoginConnected)
	e.tick(e.owner.id, mustHandle("claude"))
	expect(t, e.owner.do(http.MethodPost, base+"/claude/check", nil), http.StatusOK)
	if got := e.rowOf(e.owner.id, cliworker.Claude, 1); got.node != node || got.state != Connected {
		t.Fatalf("row = %+v", got)
	}
	if h.calls.Load() != 0 {
		t.Fatalf("the server's worker was asked %d times", h.calls.Load())
	}
	rec = e.owner.do(http.MethodPost, base+"/codex/login", nil)
	expect(t, rec, http.StatusConflict)
	if got := errorCode(t, rec); got != string(apierr.CodeCLIWorkersNoBoundary) {
		t.Fatalf("a server login under local mode with two users: %s", got)
	}
	e.svc.mode = LocalUnsafe
	rec = e.owner.do(http.MethodPost, base+"/codex/login", nil)
	expect(t, rec, http.StatusServiceUnavailable)
	if got := errorCode(t, rec); got != string(apierr.CodeCLINotInstalled) {
		t.Fatalf("a server login without the CLI: %s", got)
	}
}

func TestTheServerRecomputesURLTrust(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	c, node := e.computer(e.owner.id)
	for url, trusted := range map[string]bool{
		"https://evil.example/login": false, "https://claude.ai@evil.example/": false, "https://claude.ai.evil.example/x": false,
		"https://claude.ai/login": true, "https://console.anthropic.com/x": true,
	} {
		for _, claimed := range []bool{true, false} {
			c.mu.Lock()
			c.url, c.claimed = url, claimed
			c.mu.Unlock()
			rec := e.startOn(e.owner, "claude", node)
			expect(t, rec, http.StatusOK)
			if got := decode[cliworker.LoginInfo](t, rec); got.URLTrusted != trusted {
				t.Fatalf("%s claimed %v: trusted = %v", url, claimed, got.URLTrusted)
			}
		}
	}
}

func TestNodeLoginReplyIsStrict(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	c, node := e.computer(e.owner.id)
	good := `"state":"waiting","url_trusted":false,"needs_code":true,"started_at":"2026-01-01T00:00:00Z"`
	other := newFakeComputer(t)
	other.override = func(nodeCall) (int, string, bool) { return 200, "{}", true }
	for name, reply := range map[string]string{
		"another slot":      `{"cli":"claude","slot":"3",` + good + `}`,
		"another CLI":       `{"cli":"codex","slot":"2",` + good + `}`,
		"a missing start":   `{"cli":"claude","slot":"2","state":"waiting","url_trusted":false,"needs_code":true}`,
		"a wrong need":      `{"cli":"claude","slot":"2","state":"waiting","url_trusted":false,"needs_code":false,"started_at":"2026-01-01T00:00:00Z"}`,
		"an unknown state":  `{"cli":"claude","slot":"2","state":"done","url_trusted":false,"needs_code":true,"started_at":"2026-01-01T00:00:00Z"}`,
		"an unknown field":  `{"cli":"claude","slot":"2","extra":1,` + good + `}`,
		"a duplicate key":   `{"cli":"claude","cli":"claude","slot":"2",` + good + `}`,
		"a case variant":    `{"cli":"claude","CLI":"claude","slot":"2",` + good + `}`,
		"trailing data":     `{"cli":"claude","slot":"2",` + good + `} {}`,
		"an oversized body": `{"cli":"claude","slot":"2",` + good + `,"message":"` + strings.Repeat("a", 70<<10) + `"}`,
		"a long message":    `{"cli":"claude","slot":"2",` + good + `,"message":"` + strings.Repeat("a", 5000) + `"}`,
		"a long link":       `{"cli":"claude","slot":"2",` + good + `,"url":"https://claude.ai/` + strings.Repeat("a", 3000) + `"}`,
		"a plain http link": `{"cli":"claude","slot":"2",` + good + `,"url":"http://claude.ai/x"}`,
		"a link with space": `{"cli":"claude","slot":"2",` + good + `,"url":"https://claude.ai/x y"}`,
		"a long code":       `{"cli":"claude","slot":"2",` + good + `,"code":"` + strings.Repeat("A", 300) + `"}`,
		"a redirect":        "REDIRECT " + other.srv.URL + "/x",
	} {
		t.Run(name, func(t *testing.T) {
			c.mu.Lock()
			c.override = func(call nodeCall) (int, string, bool) {
				if call.path == "/logins" {
					return 200, reply, true
				}
				return 0, "", false
			}
			c.mu.Unlock()
			expect(t, e.startOn(e.owner, "claude-2", node), http.StatusInternalServerError)
			if e.hasRow(e.owner.id, cliworker.Claude, 2) || e.svc.pinnedNode(e.owner.id, ref{cli: cliworker.Claude, slot: "2"}) != 0 {
				t.Fatal("a refused reply left a row or a pin")
			}
			if n := other.count("", "/"); n != 0 {
				t.Fatalf("a redirect was followed: %d", n)
			}
		})
	}
}

func TestAReplyForAnotherSlotChangesNothing(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	c, node := e.computer(e.owner.id)
	expect(t, e.startOn(e.owner, "claude-2", node), http.StatusOK)
	c.mu.Lock()
	c.override = func(call nodeCall) (int, string, bool) {
		if strings.HasPrefix(call.path, "/logins/") {
			return 200, `{"cli":"claude","slot":"3","state":"connected","url_trusted":false,"needs_code":true,"started_at":"2026-01-01T00:00:00Z"}`, true
		}
		return 0, "", false
	}
	c.mu.Unlock()
	expect(t, e.owner.do(http.MethodGet, base+"/claude-2/login", nil), http.StatusInternalServerError)
	for _, slot := range []int{2, 3} {
		if e.hasRow(e.owner.id, cliworker.Claude, slot) {
			t.Fatalf("slot %d has a row", slot)
		}
	}
}

func TestARowlessNodeLoginCreatesTheRowOnTheComputer(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	c, node := e.computer(e.owner.id)
	expect(t, e.startOn(e.owner, "claude-2", node), http.StatusOK)
	if e.hasRow(e.owner.id, cliworker.Claude, 2) {
		t.Fatal("the row exists before the sign-in settled")
	}
	listed := e.owner.accountByID("claude-2")
	if listed.NodeID == nil || *listed.NodeID != node || listed.Login == nil || listed.State != Disconnected {
		t.Fatalf("a login in flight is listed as %+v", listed)
	}
	c.setState(cliworker.LoginConnected)
	e.tick(e.owner.id, mustHandle("claude-2"))
	got := e.rowOf(e.owner.id, cliworker.Claude, 2)
	if got.node != node || got.state != Connected {
		t.Fatalf("row = %+v", got)
	}
	acct := e.owner.accountByID("claude-2")
	if acct.NodeID == nil || *acct.NodeID != node || acct.State != Connected || !acct.Available {
		t.Fatalf("account = %+v", acct)
	}
	if e.svc.pinnedNode(e.owner.id, ref{cli: cliworker.Claude, slot: "2"}) != 0 {
		t.Fatal("the pin outlived the settled login")
	}
}

func TestTheWatcherSettlesANodeLogin(t *testing.T) {
	e := newTurnEnv(t)
	c, node := e.computer(e.owner.id)
	expect(t, e.startOn(e.owner, "claude-2", node), http.StatusOK)
	c.setState(cliworker.LoginConnected)
	eventually(t, "the watcher records the login", func() bool { return e.hasRow(e.owner.id, cliworker.Claude, 2) })
	eventually(t, "the watcher records the method", func() bool { return e.rowOf(e.owner.id, cliworker.Claude, 2).authMethod == "claude.ai" })
	if got := e.rowOf(e.owner.id, cliworker.Claude, 2); got.node != node {
		t.Fatalf("row = %+v", got)
	}
}

func movesDuringPoll(t *testing.T, c *fakeComputer, move func()) {
	t.Helper()
	var once sync.Once
	c.mu.Lock()
	c.state = cliworker.LoginConnected
	c.override = func(call nodeCall) (int, string, bool) {
		if call.method == http.MethodGet && strings.HasPrefix(call.path, "/logins/") {
			once.Do(move)
		}
		return 0, "", false
	}
	c.mu.Unlock()
}

func TestALateNodeLoginAfterAMoveIsDropped(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	c, a := e.computer(e.owner.id)
	_, b := e.computer(e.owner.id)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": a}), http.StatusOK)
	expect(t, e.owner.do(http.MethodPost, base+"/claude/login", nil), http.StatusOK)
	movesDuringPoll(t, c, func() { expect(t, e.owner.patch("claude", map[string]any{"node_id": b}), http.StatusOK) })
	e.tick(e.owner.id, mustHandle("claude"))
	got := e.rowOf(e.owner.id, cliworker.Claude, 1)
	if got.node != b || got.state != Reconnect {
		t.Fatalf("a login of the earlier computer connected the moved account: %+v", got)
	}
}

func TestANodeLoginDoesNotSettleOnARecreatedSlot(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	c, a := e.computer(e.owner.id)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": a}), http.StatusOK)
	first := e.rowOf(e.owner.id, cliworker.Claude, 1)
	expect(t, e.owner.do(http.MethodPost, base+"/claude/login", nil), http.StatusOK)
	movesDuringPoll(t, c, func() {
		if _, err := e.db.Exec(`DELETE FROM cli_accounts WHERE user_id = ?`, e.owner.id); err != nil {
			t.Fatal(err)
		}
		if _, err := e.db.Exec(`INSERT INTO cli_accounts (user_id, cli, slot, state, node_id) VALUES (?, 'claude', 1, 'reconnect', ?)`, e.owner.id, a); err != nil {
			t.Fatal(err)
		}
	})
	e.tick(e.owner.id, mustHandle("claude"))
	got := e.rowOf(e.owner.id, cliworker.Claude, 1)
	if got.generation == first.generation || got.state != Reconnect {
		t.Fatalf("a login of the earlier account connected its replacement: %+v", got)
	}
}

func TestARowlessNodeLoginDoesNotOverwriteARowThatAppeared(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	c, a := e.computer(e.owner.id)
	expect(t, e.startOn(e.owner, "claude-2", a), http.StatusOK)
	movesDuringPoll(t, c, func() {
		if _, err := e.db.Exec(`INSERT INTO cli_accounts (user_id, cli, slot, state) VALUES (?, 'claude', 2, 'reconnect')`, e.owner.id); err != nil {
			t.Fatal(err)
		}
	})
	e.tick(e.owner.id, mustHandle("claude-2"))
	if got := e.rowOf(e.owner.id, cliworker.Claude, 2); got.node != 0 || got.state != Reconnect {
		t.Fatalf("a row that appeared was overwritten: %+v", got)
	}
}

func TestAServerLoginStartReplacesTheNodePin(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	h := e.hooked()
	h.afterStart = &cliworker.LoginInfo{CLI: cliworker.Claude, Slot: "2", State: cliworker.LoginWaiting}
	c, node := e.computer(e.owner.id)
	expect(t, e.startOn(e.owner, "claude-2", node), http.StatusOK)
	expect(t, e.owner.do(http.MethodPost, base+"/claude-2/login", nil), http.StatusOK)
	if e.svc.pinnedNode(e.owner.id, ref{cli: cliworker.Claude, slot: "2"}) != 0 {
		t.Fatal("a server login left the computer's pin")
	}
	polls := c.count(http.MethodGet, "/logins/")
	expect(t, e.owner.do(http.MethodGet, base+"/claude-2/login", nil), http.StatusOK)
	if c.count(http.MethodGet, "/logins/") != polls {
		t.Fatal("the poll of a server login reached the computer")
	}
}

func TestNodeLoginOffline(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	h := e.hooked()
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	c, node := e.computer(e.owner.id)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	asked := h.calls.Load()
	e.link().set(node, nil)
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"start":  e.owner.do(http.MethodPost, base+"/claude/login", nil),
		"poll":   e.owner.do(http.MethodGet, base+"/claude/login", nil),
		"code":   e.owner.do(http.MethodPost, base+"/claude/login/code", map[string]string{"code": "x"}),
		"cancel": e.owner.do(http.MethodDelete, base+"/claude/login", nil),
		"check":  e.owner.do(http.MethodPost, base+"/claude/check", nil),
	} {
		expect(t, rec, http.StatusServiceUnavailable)
		if got := errorCode(t, rec); got != string(apierr.CodeCLINodeOffline) {
			t.Fatalf("%s: code = %s", name, got)
		}
	}
	e.link().set(node, c.remote())
	c.srv.CloseClientConnections()
	c.srv.Close()
	rec := e.owner.do(http.MethodGet, base+"/claude/login", nil)
	expect(t, rec, http.StatusServiceUnavailable)
	if got := errorCode(t, rec); got != string(apierr.CodeCLINodeOffline) {
		t.Fatalf("a dropped tunnel: code = %s", got)
	}
	if _, err := e.db.Exec(`UPDATE nodes SET removed_at = 5 WHERE id = ?`, node); err != nil {
		t.Fatal(err)
	}
	expect(t, e.owner.do(http.MethodGet, base+"/claude/login", nil), http.StatusNotFound)
	if h.calls.Load() != asked {
		t.Fatalf("the server's worker was asked %d times", h.calls.Load()-asked)
	}
}

func TestTheWatcherOfANodeLoginGivesUp(t *testing.T) {
	e := newTurnEnv(t)
	clock := e.clock()
	e.svc.poll = 10 * time.Millisecond
	_, node := e.computer(e.owner.id)
	expect(t, e.startOn(e.owner, "claude-2", node), http.StatusOK)
	watching := func() bool {
		e.svc.mu.Lock()
		defer e.svc.mu.Unlock()
		return len(e.svc.watching) > 0
	}
	time.Sleep(100 * time.Millisecond)
	if !watching() {
		t.Fatal("no watcher while the login is young")
	}
	clock.advance(recentLogin + time.Second)
	eventually(t, "the watcher ends", func() bool { return !watching() })
}

func TestAvailabilityIsTheComputers(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	h := e.hooked()
	h.unavailable = true
	e.svc.mode = Local
	c, node := e.computer(e.owner.id)
	expect(t, e.startOn(e.owner, "claude", node), http.StatusOK)
	c.setState(cliworker.LoginConnected)
	expect(t, e.owner.do(http.MethodGet, base+"/claude/login", nil), http.StatusOK)
	if acct := e.owner.account(cliworker.Claude); !acct.Available || acct.NodeID == nil {
		t.Fatalf("the computer has the CLI but the account is %+v", acct)
	}
	c.mu.Lock()
	c.found[cliworker.Codex] = false
	c.mu.Unlock()
	e.clock().advance(2 * healthTTL)
	rec := e.startOn(e.owner, "codex", node)
	expect(t, rec, http.StatusServiceUnavailable)
	if got := errorCode(t, rec); got != string(apierr.CodeCLINotOnComputer) {
		t.Fatalf("code = %s", got)
	}
	if h.calls.Load() != 0 {
		t.Fatalf("the server's worker was asked %d times", h.calls.Load())
	}
}

func TestTheListShowsAComputersAccountWhileItIsOffline(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	_, node := e.computer(e.owner.id)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	e.link().set(node, nil)
	acct := e.owner.account(cliworker.Claude)
	if acct.NodeID == nil || *acct.NodeID != node || acct.NodeOnline || acct.Available {
		t.Fatalf("an offline computer's account is %+v", acct)
	}
}

func TestTheHealthCacheIsPerNodeAndExpires(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	clock := e.clock()
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	e.addAccount(e.owner.id, cliworker.Claude, 2, "connected")
	a, nodeA := e.computer(e.owner.id)
	b, nodeB := e.computer(e.owner.id)
	b.mu.Lock()
	b.found[cliworker.Claude] = false
	b.mu.Unlock()
	expect(t, e.owner.patch("claude", map[string]any{"node_id": nodeA}), http.StatusOK)
	expect(t, e.owner.patch("claude-2", map[string]any{"node_id": nodeB}), http.StatusOK)
	for range 3 {
		first, second := e.owner.account(cliworker.Claude), e.owner.accountByID("claude-2")
		if !first.Available || second.Available {
			t.Fatalf("availability: %v %v", first.Available, second.Available)
		}
	}
	if a.count(http.MethodGet, "/health") != 1 || b.count(http.MethodGet, "/health") != 1 {
		t.Fatalf("health requests: %d %d", a.count(http.MethodGet, "/health"), b.count(http.MethodGet, "/health"))
	}
	clock.advance(healthTTL + time.Second)
	e.owner.account(cliworker.Claude)
	if a.count(http.MethodGet, "/health") != 2 {
		t.Fatalf("an expired answer was not asked again: %d", a.count(http.MethodGet, "/health"))
	}
}

func TestMovingToAComputerNeedsNoServerCLI(t *testing.T) {
	e := newTurnEnv(t)
	h := e.hooked()
	h.unavailable = true
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	_, node := e.computer(e.owner.id)
	rec := e.owner.patch("claude", map[string]any{"label": "x"})
	expect(t, rec, http.StatusServiceUnavailable)
	if got := errorCode(t, rec); got != string(apierr.CodeCLINotInstalled) {
		t.Fatalf("a label of a server account without the CLI: %s", got)
	}
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	expect(t, e.owner.patch("claude", map[string]any{"label": "Laptop"}), http.StatusOK)
	rec = e.owner.patch("claude", map[string]any{"node_id": nil})
	expect(t, rec, http.StatusServiceUnavailable)
	if got := errorCode(t, rec); got != string(apierr.CodeCLINotInstalled) {
		t.Fatalf("moving back without the CLI: %s", got)
	}
	if got := e.rowOf(e.owner.id, cliworker.Claude, 1); got.node != node || got.label != "Laptop" {
		t.Fatalf("row = %+v", got)
	}
	e.svc.mode = Local
	expect(t, e.owner.patch("claude", map[string]any{"label": "again"}), http.StatusOK)
}

func TestLoginStartBodyIsStrict(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	h := e.hooked()
	h.afterStart = &cliworker.LoginInfo{CLI: cliworker.Claude, State: cliworker.LoginWaiting}
	c, node := e.computer(e.owner.id)
	for name, body := range map[string]string{
		"empty": "", "an empty object": `{}`, "null": `{"node_id":null}`,
	} {
		t.Run(name, func(t *testing.T) { expect(t, e.owner.raw(http.MethodPost, base+"/claude/login", body), http.StatusOK) })
	}
	for name, body := range map[string]string{
		"a string": `{"node_id":"7"}`, "a float": `{"node_id":1.5}`, "a duplicate": `{"node_id":null,"node_id":1}`,
		"a case variant": `{"Node_ID":1}`, "an unknown field": `{"node_id":null,"x":1}`, "trailing data": `{} {}`, "not an object": `7`, "a top level null": `null`,
	} {
		t.Run(name, func(t *testing.T) {
			rec := e.owner.raw(http.MethodPost, base+"/claude/login", body)
			expect(t, rec, http.StatusBadRequest)
			if got := errorCode(t, rec); got != string(apierr.CodeInvalidJSON) {
				t.Fatalf("code = %s", got)
			}
		})
	}
	if c.count("", "/") != 0 {
		t.Fatal("a refused body reached the computer")
	}
	_ = node
}

func TestALoginNamingAnotherPlaceIsRefused(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	e.addAccount(e.owner.id, cliworker.Codex, 1, "connected")
	c, node := e.computer(e.owner.id)
	expect(t, e.owner.patch("codex", map[string]any{"node_id": node}), http.StatusOK)
	before := len(c.all())
	rec := e.startOn(e.owner, "claude", node)
	expect(t, rec, http.StatusConflict)
	if got := errorCode(t, rec); got != string(apierr.CodeCLIAccountElsewhere) {
		t.Fatalf("a server account named a computer: %s", got)
	}
	rec = e.owner.do(http.MethodPost, base+"/codex/login", map[string]any{"node_id": nil})
	expect(t, rec, http.StatusConflict)
	if got := errorCode(t, rec); got != string(apierr.CodeCLIAccountElsewhere) {
		t.Fatalf("a computer's account named the server: %s", got)
	}
	if len(c.all()) != before {
		t.Fatal("a refused start reached the computer")
	}
}

func TestACheckOnAComputerUsesItsStatus(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	h := e.hooked()
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	c, node := e.computer(e.owner.id)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	asked := h.calls.Load()
	c.mu.Lock()
	c.loggedIn = true
	c.mu.Unlock()
	expect(t, e.owner.do(http.MethodPost, base+"/claude/check", nil), http.StatusOK)
	if got := e.rowOf(e.owner.id, cliworker.Claude, 1); got.state != Connected || got.authMethod != "claude.ai" || got.node != node {
		t.Fatalf("row = %+v", got)
	}
	c.mu.Lock()
	c.loggedIn = false
	c.mu.Unlock()
	expect(t, e.owner.do(http.MethodPost, base+"/claude/check", nil), http.StatusOK)
	if got := e.rowOf(e.owner.id, cliworker.Claude, 1); got.state != Reconnect {
		t.Fatalf("row = %+v", got)
	}
	if h.calls.Load() != asked {
		t.Fatalf("the server's worker was asked %d times", h.calls.Load()-asked)
	}
}

func TestNodeLoginIsOffWhenCLIWorkersAre(t *testing.T) {
	e := newTurnEnv(t)
	c, node := e.computer(e.owner.id)
	e.svc.mode = Off
	rec := e.startOn(e.owner, "claude", node)
	expect(t, rec, http.StatusConflict)
	if got := errorCode(t, rec); got != string(apierr.CodeCLIWorkersOff) {
		t.Fatalf("code = %s", got)
	}
	if len(c.all()) != 0 {
		t.Fatal("a request reached the computer")
	}
}

type nilLink struct{}

func (nilLink) Online(int64) bool { return true }

func (nilLink) AsksAlways(int64) bool { return false }

func (nilLink) Remote(int64, int64) (*cliworker.Remote, error) { return nil, nil }

func TestNodeLoginWithoutALinkIsOffline(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	node := e.addNode(e.owner.id, e.ws, "Laptop")
	for name, set := range map[string]func(){
		"no directory":          func() {},
		"a directory only":      func() { e.svc.SetNodes(fakeNodes{node: true}) },
		"a link with no remote": func() { e.svc.SetNodes(nilLink{}) },
	} {
		t.Run(name, func(t *testing.T) {
			set()
			rec := e.startOn(e.owner, "claude", node)
			expect(t, rec, http.StatusServiceUnavailable)
			if got := errorCode(t, rec); got != string(apierr.CodeCLINodeOffline) {
				t.Fatalf("code = %s", got)
			}
		})
	}
}

func TestALoginOnAComputersAccountReconnectsIt(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	c, node := e.computer(e.owner.id)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	before := e.rowOf(e.owner.id, cliworker.Claude, 1)
	if before.state != Reconnect {
		t.Fatalf("row = %+v", before)
	}
	expect(t, e.owner.do(http.MethodPost, base+"/claude/login", nil), http.StatusOK)
	c.setState(cliworker.LoginConnected)
	e.tick(e.owner.id, mustHandle("claude"))
	if got := e.rowOf(e.owner.id, cliworker.Claude, 1); got.state != Connected || got.node != node || got.generation != before.generation {
		t.Fatalf("row = %+v", got)
	}
}

func TestAStaleAttemptCannotSettle(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	c, a := e.computer(e.owner.id)
	expect(t, e.startOn(e.owner, "claude-2", a), http.StatusOK)
	key := watchKey{e.owner.id, ref{cli: cliworker.Claude, slot: "2"}}
	movesDuringPoll(t, c, func() {
		e.svc.mu.Lock()
		e.svc.attempts++
		e.svc.logins[key] = loginPin{node: a, attempt: e.svc.attempts}
		e.svc.mu.Unlock()
	})
	e.tick(e.owner.id, mustHandle("claude-2"))
	if e.hasRow(e.owner.id, cliworker.Claude, 2) {
		t.Fatal("a reply of an earlier attempt made the row")
	}
}

func TestALateServerReplyDoesNotTakeOverANodeAttempt(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	_, a := e.computer(e.owner.id)
	expect(t, e.startOn(e.owner, "claude-2", a), http.StatusOK)
	late := cliworker.LoginInfo{CLI: cliworker.Claude, Slot: "2", State: cliworker.LoginConnected, StartedAt: time.Now()}
	if err := e.svc.settle(context.Background(), e.owner.id, late, false); err != nil {
		t.Fatal(err)
	}
	if e.hasRow(e.owner.id, cliworker.Claude, 2) {
		t.Fatal("a server reply made a row over a computer's sign-in")
	}
}

func TestASettleNeedsTheComputerAndItsOwnerToStillBeLiveAtTheWrite(t *testing.T) {
	for name, lose := range map[string]func(e *turnEnv, node int64) error{
		"the last workspace grant removed": func(e *turnEnv, node int64) error {
			_, err := e.db.Exec(`DELETE FROM node_workspaces WHERE node_id = ?`, node)
			return err
		},
		"an account deletion requested": func(e *turnEnv, _ int64) error {
			_, err := e.db.Exec(`INSERT INTO account_deletions (user_id, requested_at, purge_at) VALUES (?, '2026-12-01T00:00:00Z', '2027-01-01T00:00:00Z')`, e.owner.id)
			return err
		},
	} {
		for kind, existing := range map[string]bool{"a new slot": false, "an existing account": true} {
			t.Run(name+"/"+kind, func(t *testing.T) {
				e := newTurnEnv(t)
				e.quiet()
				c, a := e.computer(e.owner.id)
				handle := "claude-2"
				if existing {
					e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
					expect(t, e.owner.patch("claude", map[string]any{"node_id": a}), http.StatusOK)
					handle = "claude"
					expect(t, e.owner.do(http.MethodPost, base+"/claude/login", nil), http.StatusOK)
				} else {
					expect(t, e.startOn(e.owner, handle, a), http.StatusOK)
				}
				c.mu.Lock()
				c.state = cliworker.LoginConnected
				c.override = func(call nodeCall) (int, string, bool) {
					if strings.HasPrefix(call.path, "/status/") {
						if err := lose(e, a); err != nil {
							t.Error(err)
						}
					}
					return 0, "", false
				}
				c.mu.Unlock()
				e.tick(e.owner.id, mustHandle(handle))
				if existing {
					if got := e.rowOf(e.owner.id, cliworker.Claude, 1); got.state != Reconnect {
						t.Fatalf("a computer that stopped being live connected an account: %+v", got)
					}
				} else if e.hasRow(e.owner.id, cliworker.Claude, 2) {
					t.Fatal("a computer that stopped being live made a row")
				}
			})
		}
	}
}

func TestDisconnectingEndsARowlessAttempt(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	e.hooked()
	c, a := e.computer(e.owner.id)
	expect(t, e.startOn(e.owner, "claude-2", a), http.StatusOK)
	handle := ref{cli: cliworker.Claude, slot: "2"}
	tgt, err := e.svc.loginTarget(context.Background(), e.owner.id, handle)
	if err != nil {
		t.Fatal(err)
	}
	e.owner.do(http.MethodDelete, base+"/claude-2", nil)
	if e.svc.pinnedNode(e.owner.id, handle) != 0 {
		t.Fatal("a disconnect left the attempt")
	}
	c.setState(cliworker.LoginConnected)
	info, _, _ := tgt.api.LoginInfo(e.owner.id, handle.cli, handle.slot)
	if err := e.svc.settleNode(context.Background(), e.owner.id, handle, info, tgt); err != nil {
		t.Fatal(err)
	}
	if e.hasRow(e.owner.id, cliworker.Claude, 2) {
		t.Fatal("a late success recreated a disconnected account")
	}
}

func TestMovingToAnOfflineComputerIsNotReportedAvailable(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	_, node := e.computer(e.owner.id)
	e.link().set(node, nil)
	rec := e.owner.patch("claude", map[string]any{"node_id": node})
	expect(t, rec, http.StatusOK)
	if acct := decode[Account](t, rec); acct.Available || acct.NodeOnline || acct.NodeID == nil {
		t.Fatalf("account = %+v", acct)
	}
}

func TestAnAttemptTheServerLostSettlesNothingButCheckStillReconnects(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	c, node := e.computer(e.owner.id)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	expect(t, e.owner.do(http.MethodPost, base+"/claude/login", nil), http.StatusOK)
	e.svc.mu.Lock()
	clear(e.svc.logins)
	e.svc.mu.Unlock()
	c.setState(cliworker.LoginConnected)
	if !e.tick(e.owner.id, mustHandle("claude")) {
		t.Fatal("the watcher kept polling for an attempt the server lost")
	}
	if got := e.rowOf(e.owner.id, cliworker.Claude, 1); got.state != Reconnect {
		t.Fatalf("a sign-in with no attempt behind it settled: %+v", got)
	}
	expect(t, e.owner.do(http.MethodPost, base+"/claude/check", nil), http.StatusOK)
	if got := e.rowOf(e.owner.id, cliworker.Claude, 1); got.state != Connected || got.node != node {
		t.Fatalf("a check did not reconnect it: %+v", got)
	}
}

func TestASecondStartGivesTheWatcherItsOwnWindow(t *testing.T) {
	e := newTurnEnv(t)
	clock := e.clock()
	e.svc.poll = 10 * time.Millisecond
	c, node := e.computer(e.owner.id)
	expect(t, e.startOn(e.owner, "claude-2", node), http.StatusOK)
	clock.advance(recentLogin - time.Minute)
	expect(t, e.startOn(e.owner, "claude-2", node), http.StatusOK)
	clock.advance(2 * time.Minute)
	time.Sleep(200 * time.Millisecond)
	c.setState(cliworker.LoginConnected)
	eventually(t, "the later start is recorded", func() bool { return e.hasRow(e.owner.id, cliworker.Claude, 2) })
}

func TestDisconnectingARowlessAttemptNeedsNoServerGate(t *testing.T) {
	for name, tune := range map[string]func(e *turnEnv, h *hookWorker){
		"local mode with two users": func(e *turnEnv, _ *hookWorker) { e.svc.mode = Local },
		"no CLI on the server":      func(_ *turnEnv, h *hookWorker) { h.unavailable = true },
	} {
		t.Run(name, func(t *testing.T) {
			e := newTurnEnv(t)
			e.quiet()
			h := e.hooked()
			_, a := e.computer(e.owner.id)
			expect(t, e.startOn(e.owner, "claude-2", a), http.StatusOK)
			tune(e, h)
			expect(t, e.owner.do(http.MethodDelete, base+"/claude-2", nil), http.StatusNoContent)
			if e.svc.pinnedNode(e.owner.id, ref{cli: cliworker.Claude, slot: "2"}) != 0 {
				t.Fatal("the attempt outlived its disconnect")
			}
			if h.calls.Load() != 0 {
				t.Fatalf("the server's worker was asked %d times", h.calls.Load())
			}
		})
	}
}

func TestDisconnectWaitsForASettlementInProgress(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	e.hooked()
	_, a := e.computer(e.owner.id)
	expect(t, e.startOn(e.owner, "claude-2", a), http.StatusOK)
	handle := ref{cli: cliworker.Claude, slot: "2"}
	key := watchKey{e.owner.id, handle}
	unlock := e.svc.lockAccount(key)
	done := make(chan int, 1)
	go func() { done <- e.owner.do(http.MethodDelete, base+"/claude-2", nil).Code }()
	select {
	case code := <-done:
		t.Fatalf("a disconnect finished while a settlement held the account: %d", code)
	case <-time.After(300 * time.Millisecond):
	}
	if _, err := e.db.Exec(`INSERT INTO cli_accounts (user_id, cli, slot, state, node_id) VALUES (?, 'claude', 2, 'connected', ?)`, e.owner.id, a); err != nil {
		t.Fatal(err)
	}
	e.svc.mu.Lock()
	delete(e.svc.logins, key)
	e.svc.mu.Unlock()
	unlock()
	if code := <-done; code != http.StatusNoContent {
		t.Fatalf("status = %d", code)
	}
	if e.hasRow(e.owner.id, cliworker.Claude, 2) {
		t.Fatal("a disconnect left the account its settlement made")
	}
}

func TestDisconnectingOnAComputerIsOffWhenCLIWorkersAre(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	_, a := e.computer(e.owner.id)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": a}), http.StatusOK)
	e.svc.mode = Off
	rec := e.owner.do(http.MethodDelete, base+"/claude", nil)
	expect(t, rec, http.StatusConflict)
	if got := errorCode(t, rec); got != string(apierr.CodeCLIWorkersOff) {
		t.Fatalf("code = %s", got)
	}
	if !e.hasRow(e.owner.id, cliworker.Claude, 1) {
		t.Fatal("the account was removed")
	}
}

func (s *Service) pinnedNode(user int64, a ref) int64 { return s.pinOf(watchKey{user, a}).node }

func TestARepeatedStartDoesNotLoseTheRowOfAnEarlierPoll(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	c, a := e.computer(e.owner.id)
	expect(t, e.startOn(e.owner, "claude-2", a), http.StatusOK)
	movesDuringPoll(t, c, func() { expect(t, e.startOn(e.owner, "claude-2", a), http.StatusOK) })
	e.tick(e.owner.id, mustHandle("claude-2"))
	if e.hasRow(e.owner.id, cliworker.Claude, 2) {
		t.Fatal("a reply read under the earlier attempt made the row")
	}
	e.tick(e.owner.id, mustHandle("claude-2"))
	if !e.hasRow(e.owner.id, cliworker.Claude, 2) {
		t.Fatal("the later attempt never made its row")
	}
}

func TestACheckOfAnEarlierPlacementChangesNothingOfTheCurrentOne(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	c, a := e.computer(e.owner.id)
	_, b := e.computer(e.owner.id)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": b}), http.StatusOK)
	if _, err := e.db.Exec(`UPDATE cli_accounts SET state = 'connected' WHERE user_id = ?`, e.owner.id); err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	c.loggedIn = false
	c.mu.Unlock()
	rec := httptest.NewRecorder()
	e.svc.handleCheck(rec, httptest.NewRequest(http.MethodPost, base+"/claude/check", nil), e.owner.id, ref{cli: cliworker.Claude}, e.svc.targetFor(a))
	if got := e.rowOf(e.owner.id, cliworker.Claude, 1); got.state != Connected || got.node != b {
		t.Fatalf("a status of the earlier computer changed the account: %+v", got)
	}
}

func TestTheTargetOfAComputersAccountIsReadUnderTheAccountLock(t *testing.T) {
	e := newTurnEnv(t)
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	_, node := e.computer(e.owner.id)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	unlock := e.svc.lockAccount(watchKey{e.owner.id, ref{cli: cliworker.Claude}})
	done := make(chan struct{})
	go func() {
		_, _ = e.svc.loginTarget(context.Background(), e.owner.id, ref{cli: cliworker.Claude})
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("the target was read while a start or move held the account")
	case <-time.After(300 * time.Millisecond):
	}
	unlock()
	<-done
}

func TestAPinOfAnEarlierPlacementIsNotUsedForTheRowItNoLongerMatches(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	_, a := e.computer(e.owner.id)
	cb, b := e.computer(e.owner.id)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": a}), http.StatusOK)
	expect(t, e.owner.do(http.MethodPost, base+"/claude/login", nil), http.StatusOK)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": b}), http.StatusOK)
	cb.setState(cliworker.LoginConnected)
	e.tick(e.owner.id, mustHandle("claude"))
	if got := e.rowOf(e.owner.id, cliworker.Claude, 1); got.state != Reconnect || got.node != b {
		t.Fatalf("a sign-in of an attempt made for the earlier placement settled the account: %+v", got)
	}
}

func TestAnAccountIsBuiltFromOnePlacement(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	c, a := e.computer(e.owner.id)
	_, b := e.computer(e.owner.id)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": a}), http.StatusOK)
	expect(t, e.owner.do(http.MethodPost, base+"/claude/login", nil), http.StatusOK)
	movesDuringPoll(t, c, func() { expect(t, e.owner.patch("claude", map[string]any{"node_id": b}), http.StatusOK) })
	c.setState(cliworker.LoginWaiting)
	c.mu.Lock()
	c.url = "https://claude.ai/from-the-earlier-computer"
	c.mu.Unlock()
	acct := e.owner.account(cliworker.Claude)
	if acct.NodeID == nil || *acct.NodeID != b || (acct.Login != nil && acct.Login.URL == c.url) {
		t.Fatalf("an account that moved mid-read is shown as %+v", acct)
	}
}

func mustHandle(h string) ref {
	a, ok := parseHandle(h)
	if !ok {
		panic(h)
	}
	return a
}

func (e *turnEnv) tick(user int64, a ref) bool {
	key := watchKey{user, a}
	e.svc.mu.Lock()
	b := e.svc.begun[key]
	e.svc.mu.Unlock()
	return e.svc.watchTick(user, a, b)
}

func TestNodeLoginRequestsCarryThePinnedAttempt(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	e.hooked()
	c, node := e.computer(e.owner.id)
	expect(t, e.startOn(e.owner, "claude-2", node), http.StatusOK)
	expect(t, e.owner.do(http.MethodGet, base+"/claude-2/login", nil), http.StatusOK)
	expect(t, e.owner.do(http.MethodPost, base+"/claude-2/login/code", map[string]string{"code": "abc"}), http.StatusAccepted)
	polls := c.count(http.MethodGet, "/logins/")
	expect(t, e.owner.do(http.MethodGet, base, nil), http.StatusOK)
	if c.count(http.MethodGet, "/logins/") == polls {
		t.Fatal("the list did not read the sign-in in flight")
	}
	expect(t, e.owner.do(http.MethodDelete, base+"/claude-2/login", nil), http.StatusNoContent)
	want := strconv.FormatInt(cliworker.AttemptOf(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)), 10)
	asked := 0
	for _, call := range c.all() {
		switch {
		case strings.HasPrefix(call.path, "/logins/"):
			asked++
			if got := call.values().Get("attempt"); got != want {
				t.Fatalf("%s %s?%s carried attempt %q", call.method, call.path, call.query, got)
			}
		case call.values().Has("attempt"):
			t.Fatalf("%s %s?%s carried an attempt", call.method, call.path, call.query)
		}
	}
	if asked < 4 {
		t.Fatalf("only %d requests carried an attempt", asked)
	}
}

func TestNodeLoginMutationsWithoutAPinNeverLeave(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	e.hooked()
	c, _ := e.onComputer("claude-3", 3)
	expect(t, e.owner.do(http.MethodDelete, base+"/claude-3/login", nil), http.StatusNotFound)
	expect(t, e.owner.do(http.MethodPost, base+"/claude-3/login/code", map[string]string{"code": "abc"}), http.StatusNotFound)
	if n := c.count(http.MethodDelete, "/logins/") + c.count(http.MethodPost, "/logins/"); n != 0 {
		t.Fatalf("%d mutations reached the computer with no attempt to name", n)
	}
	expect(t, e.owner.do(http.MethodGet, base+"/claude-3/login", nil), http.StatusOK)
	for _, call := range c.all() {
		if strings.HasPrefix(call.path, "/logins/") && call.values().Has("attempt") {
			t.Fatalf("a poll with no pin named an attempt: %s", call.query)
		}
	}
}
