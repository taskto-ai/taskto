package agentbrowser

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/nodes"
)

type stubNodes struct {
	*nodes.Service
	online  atomic.Bool
	remote  browser.Browsers
	remotes atomic.Int64
}

func (s *stubNodes) BrowserLocation(ctx context.Context, user int64) (browser.Location, error) {
	loc, err := s.Service.BrowserLocation(ctx, user)
	if err == nil && loc.Kind == browser.OnComputer && !loc.Gone {
		loc.Online = s.online.Load()
	}
	return loc, err
}

func (s *stubNodes) BrowserNode(ctx context.Context, user, workspace int64) (browser.Computer, bool, error) {
	c, chosen, err := s.Service.BrowserNode(ctx, user, workspace)
	c.Online = s.online.Load()
	return c, chosen, err
}

func (s *stubNodes) BrowserRemote(_ context.Context, _, _, _ int64) (browser.Browsers, error) {
	s.remotes.Add(1)
	return s.remote, nil
}

type computerFake struct {
	*fakeBrowsers
	doErr    error
	onDo     func()
	onStart  func()
	statuses map[browser.Kind]browser.State
	statusN  atomic.Int64
	starts   atomic.Int64
	did      atomic.Int64
}

func (c *computerFake) Status(ctx context.Context, a cliowner.Account) (map[browser.Kind]browser.State, error) {
	c.statusN.Add(1)
	if c.statuses != nil {
		return c.statuses, nil
	}
	return c.fakeBrowsers.Status(ctx, a)
}

func (c *computerFake) Start(ctx context.Context, a cliowner.Account, kind browser.Kind, o ...browser.StartOption) error {
	c.starts.Add(1)
	if c.onStart != nil {
		c.onStart()
	}
	return c.fakeBrowsers.Start(ctx, a, kind, o...)
}

func (c *computerFake) Do(ctx context.Context, a cliowner.Account, act browser.Action, o ...browser.StartOption) (browser.Result, error) {
	if act.Op == browser.OpLogins {
		return c.fakeBrowsers.Do(ctx, a, act, o...)
	}
	c.did.Add(1)
	if c.onDo != nil {
		c.onDo()
	}
	if c.doErr != nil {
		return browser.Result{}, c.doErr
	}
	return c.fakeBrowsers.Do(ctx, a, act, o...)
}

type dispatchEnv struct {
	*locEnv
	stub *stubNodes
	comp *computerFake
	node int64
}

func newDispatchEnv(t *testing.T) *dispatchEnv {
	t.Helper()
	l := newLocEnv(t)
	comp := &computerFake{fakeBrowsers: newFake()}
	stub := &stubNodes{Service: l.nodes, remote: comp}
	stub.online.Store(true)
	l.svc.WithNodes(stub)
	d := &dispatchEnv{locEnv: l, stub: stub, comp: comp}
	d.node = l.node(l.owner.id, l.ws)
	l.choose(d.node)
	return d
}

func (d *dispatchEnv) call(tool, args string) (any, error) {
	return d.svc.Call(context.Background(), d.ws, d.owner.id, 1, tool, json.RawMessage(args))
}

func (d *dispatchEnv) serverQuiet(t *testing.T) {
	t.Helper()
	if d.serverTouched() {
		t.Fatal("the server's browser was reached")
	}
}

func TestAComputerChoiceGoesToTheComputerAndNeverTheServer(t *testing.T) {
	d := newDispatchEnv(t)
	st := decode[Status](t, d.owner.do(http.MethodGet, base, nil))
	if !st.Enabled || st.Location.Kind != browser.OnComputer || len(st.Browsers) != 2 {
		t.Fatalf("status %+v", st)
	}
	if rec := d.owner.do(http.MethodPost, base+"/start", map[string]string{"browser": "personal"}); rec.Code != http.StatusOK || !decode[Status](t, rec).Browsers[browser.Personal].Running {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	if _, err := d.call("browser_open", `{"url":"https://example.com"}`); err != nil {
		t.Fatal(err)
	}
	if rec := d.owner.do(http.MethodPost, base+"/stop", map[string]string{"browser": "personal"}); rec.Code != http.StatusNoContent {
		t.Fatalf("stop: %d %s", rec.Code, rec.Body)
	}
	if d.comp.did.Load() != 1 || d.comp.starts.Load() != 1 {
		t.Fatalf("the computer saw %d actions and %d starts", d.comp.did.Load(), d.comp.starts.Load())
	}
	d.serverQuiet(t)
}

func TestAnotherPersonsToolsNeverReachMyComputer(t *testing.T) {
	d := newDispatchEnv(t)
	if _, err := d.svc.Call(context.Background(), d.ws, d.member.id, 1, "browser_tabs", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	if d.comp.did.Load() != 0 || d.stub.remotes.Load() != 0 {
		t.Fatal("another person's tool reached the computer")
	}
	if rec := d.member.do(http.MethodPost, base+"/start", map[string]string{"browser": "personal"}); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if d.comp.starts.Load() != 0 {
		t.Fatal("another person's start reached the computer")
	}
}

func TestAnOfflineOrRemovedComputerDoesNotFallBackToTheServer(t *testing.T) {
	d := newDispatchEnv(t)
	d.stub.online.Store(false)
	for _, path := range []string{"/start", "/stop"} {
		rec := d.owner.do(http.MethodPost, base+path, map[string]string{"browser": "personal"})
		if rec.Code != http.StatusServiceUnavailable || codeOf(t, rec) != "browser_node_offline" {
			t.Errorf("%s offline: %d %s", path, rec.Code, rec.Body)
		}
	}
	if _, err := d.call("browser_tabs", `{}`); refusalCode(err) != apierr.CodeBrowserNodeOffline {
		t.Errorf("a tool offline: %v", err)
	}
	if st := decode[Status](t, d.owner.do(http.MethodGet, base, nil)); st.Enabled || st.ReasonCode != apierr.CodeBrowserNodeOffline || st.Location.Online {
		t.Errorf("status offline: %+v", st)
	}
	if d.comp.statusN.Load() != 0 || d.stub.remotes.Load() != 0 {
		t.Fatal("the status contacted an offline computer")
	}
	d.stub.online.Store(true)
	if err := d.nodes.Revoke(context.Background(), d.owner.id, d.node); err != nil {
		t.Fatal(err)
	}
	if _, err := d.call("browser_tabs", `{}`); refusalCode(err) != apierr.CodeBrowserNodeGone {
		t.Errorf("a tool, removed: %v", err)
	}
	if rec := d.owner.do(http.MethodPost, base+"/start", map[string]string{"browser": "personal"}); rec.Code != http.StatusConflict || codeOf(t, rec) != "browser_node_gone" {
		t.Errorf("start, removed: %d %s", rec.Code, rec.Body)
	}
	d.serverQuiet(t)
	if d.comp.did.Load() != 0 || d.comp.starts.Load() != 0 {
		t.Fatal("a removed computer was contacted")
	}
}

func TestTheServersBrowserSwitchStillComesFirstForAComputer(t *testing.T) {
	l := newLocEnv(t)
	stub := &stubNodes{Service: l.nodes, remote: &computerFake{fakeBrowsers: newFake()}}
	stub.online.Store(true)
	svc := New(nil, nil, testAccount).WithNodes(stub)
	n := l.node(l.owner.id, l.ws)
	l.choose(n)
	if _, err := svc.Call(context.Background(), l.ws, l.owner.id, 1, "browser_tabs", json.RawMessage(`{}`)); refusalCode(err) != apierr.CodeBrowserOff {
		t.Fatalf("with -browser off: %v", err)
	}
	if stub.remotes.Load() != 0 {
		t.Fatal("the computer was reached with the operator's switch off")
	}
	single := New(l.b, func(context.Context, int64) error { return cliaccounts.ErrNoBoundary }, testAccount).WithNodes(stub)
	if _, err := single.Call(context.Background(), l.ws, l.owner.id, 1, "browser_tabs", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("a computer is the boundary in single-user mode: %v", err)
	}
}

func TestBrowserToolRefusedInAWorkspaceTheComputerDoesNotServe(t *testing.T) {
	d := newDispatchEnv(t)
	other := d.ws + 1
	if _, err := d.svc.Call(context.Background(), other, d.owner.id, 1, "browser_tabs", json.RawMessage(`{}`)); refusalCode(err) != apierr.CodeNodeWorkspaceRemoved {
		t.Fatalf("a workspace the computer doesn't serve: %v", err)
	}
	if d.comp.did.Load() != 0 {
		t.Fatal("the computer was asked")
	}
	d.serverQuiet(t)
	if _, err := d.call("browser_tabs", `{}`); err != nil {
		t.Fatalf("the served workspace stopped working: %v", err)
	}
}

func toolNotes(t *testing.T, call func(tool, args string) (any, error)) (help, signIn string) {
	t.Helper()
	out, err := call("browser_help", `{"tab":"T1","reason":"login","message":"sign in"}`)
	if err != nil {
		t.Fatal(err)
	}
	help = out.(map[string]any)["note"].(string)
	out, err = call("browser_snapshot", `{"tab":"login"}`)
	if err != nil {
		t.Fatal(err)
	}
	signIn = out.(map[string]any)["note"].(string)
	return help, signIn
}

func TestToolNotesNameTheComputerNotTheLiveView(t *testing.T) {
	d := newDispatchEnv(t)
	d.comp.set(d.owner.id, browser.Personal, true)
	const name = "Zephyrine's Studio Mac"
	if _, err := d.db.Exec(`UPDATE nodes SET name=? WHERE id=?`, name, d.node); err != nil {
		t.Fatal(err)
	}
	help, signIn := toolNotes(t, d.call)
	if !strings.Contains(help, "raised in the browser window on their own computer") || !strings.Contains(help, "there is no live view") || strings.Contains(help, "take over the browser") {
		t.Errorf("help note: %s", help)
	}
	if !strings.Contains(signIn, "in the browser window on their own computer") || strings.Contains(signIn, "in the browser.") {
		t.Errorf("sign-in note: %s", signIn)
	}
	for _, note := range []string{help, signIn} {
		for _, name := range []string{"laptop", "Zephyrine", name} {
			if strings.Contains(note, name) {
				t.Errorf("the computer's name %q is in %q", name, note)
			}
		}
	}
}

func TestToolNotesForTheServerAreUnchanged(t *testing.T) {
	d := newDispatchEnv(t)
	help, signIn := toolNotes(t, func(tool, args string) (any, error) {
		return d.svc.Call(context.Background(), d.ws, d.member.id, 1, tool, json.RawMessage(args))
	})
	const wantHelp = "The user now sees your message and is asked to take over the browser. End your turn now, " +
		"saying in one short sentence what they need to do. They will reply when they are done, " +
		"or that they won't do it now; then take a new snapshot before you go on."
	const wantSignIn = "This page asks for a password. Don't ask the user for it in the chat, and don't " +
		"submit the form: if you need to be signed in, call browser_help (reason login) so they sign in " +
		"themselves in the browser."
	if help != wantHelp || signIn != wantSignIn {
		t.Errorf("help %q, sign-in %q", help, signIn)
	}
}

func TestAPausedComputerIsNamedToTheAgentAndToThePerson(t *testing.T) {
	d := newDispatchEnv(t)
	for refusal, code := range map[error]apierr.Code{browser.ErrNodePaused: apierr.CodeNodePaused, browser.ErrNodeUnsafe: apierr.CodeNodeAccountUnsafe} {
		d.comp.doErr = refusal
		_, err := d.call("browser_open", `{"url":"https://example.com"}`)
		var r *agenttools.Refusal
		if !errors.As(err, &r) || r.Code != code || strings.Contains(r.Message, "may or may not") {
			t.Fatalf("%v", err)
		}
		rec := httptest.NewRecorder()
		browserError(rec, httptest.NewRequest(http.MethodPost, "/", nil), refusal)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), string(code)) {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
	}
}

func TestOutcomeUnknownWordingIsOnPageChangingToolsOnly(t *testing.T) {
	d := newDispatchEnv(t)
	for _, failure := range []error{browser.ErrNodeOffline, browser.ErrNodeFailed, &browser.Withdrawn{Err: apierr.New(http.StatusConflict, apierr.CodeBrowserLocationMoved, "moved"), Sent: true}} {
		d.comp.doErr = failure
		for tool, args := range map[string]string{
			"browser_open": `{"url":"https://example.com"}`, "browser_navigate": `{"tab":"T1","url":"https://example.com"}`,
			"browser_click": `{"tab":"T1","ref":"e1"}`, "browser_type": `{"tab":"T1","ref":"e1","text":"a"}`,
			"browser_press": `{"tab":"T1","key":"Enter"}`, "browser_close": `{"tab":"T1"}`,
			"browser_help": `{"tab":"T1","reason":"login","message":"sign in"}`,
			"browser_tabs": `{}`, "browser_snapshot": `{"tab":"T1"}`,
		} {
			_, err := d.call(tool, args)
			var r *agenttools.Refusal
			if !errors.As(err, &r) {
				t.Fatalf("%s: %v", tool, err)
			}
			if has := strings.Contains(r.Message, "may or may not have happened"); has != (tool != "browser_tabs" && tool != "browser_snapshot") {
				t.Errorf("%s with %v: %q", tool, failure, r.Message)
			}
			if errors.Is(failure, browser.ErrNodeOffline) && r.Code != apierr.CodeBrowserNodeOffline {
				t.Errorf("%s: the code is %q", tool, r.Code)
			}
		}
	}
	d.comp.doErr = &browser.Withdrawn{Err: apierr.New(http.StatusConflict, apierr.CodeBrowserLocationMoved, "moved")}
	_, err := d.call("browser_click", `{"tab":"T1","ref":"e1"}`)
	var r *agenttools.Refusal
	if !errors.As(err, &r) || strings.Contains(r.Message, "may or may not") {
		t.Errorf("a call that was never sent: %v", err)
	}
	d.serverQuiet(t)
}

func TestStatusShowsWhyAComputerCannotShowTheBrowser(t *testing.T) {
	d := newDispatchEnv(t)
	d.comp.statuses = map[browser.Kind]browser.State{
		browser.Personal: {Reason: "no_display"}, browser.Testing: {Available: true},
	}
	if st := decode[Status](t, d.owner.do(http.MethodGet, base, nil)); !st.Enabled || st.Browsers[browser.Personal].Reason != "no_display" || !st.Browsers[browser.Testing].Available {
		t.Fatalf("a working testing browser: %+v", st)
	}
	d.comp.statuses = map[browser.Kind]browser.State{browser.Personal: {Reason: "no_display"}, browser.Testing: {Reason: "no_chrome"}}
	if st := decode[Status](t, d.owner.do(http.MethodGet, base, nil)); st.Enabled || st.ReasonCode != apierr.CodeBrowserNoDisplay {
		t.Fatalf("no display: %+v", st)
	}
	d.comp.statuses = map[browser.Kind]browser.State{browser.Personal: {Reason: "no_chrome"}, browser.Testing: {Reason: "no_chrome"}}
	if st := decode[Status](t, d.owner.do(http.MethodGet, base, nil)); st.Enabled || st.ReasonCode != apierr.CodeBrowserNotInstalled {
		t.Fatalf("no chrome: %+v", st)
	}
	d.comp.doErr = browser.ErrNoDisplay
	if _, err := d.call("browser_open", `{"url":"https://example.com"}`); refusalCode(err) != apierr.CodeBrowserNoDisplay {
		t.Errorf("the tool's answer: %v", err)
	}
}

func TestLiveViewOnAComputerIs409AndTouchesNothing(t *testing.T) {
	d := newDispatchEnv(t)
	rec := d.owner.do(http.MethodGet, base+"/live", nil)
	if rec.Code != http.StatusConflict || codeOf(t, rec) != "browser_on_computer" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if d.stub.remotes.Load() != 0 || d.comp.statusN.Load() != 0 || len(d.comp.lives) != 0 {
		t.Fatal("the live view touched the computer")
	}
	d.serverQuiet(t)
}

func TestTheChoiceIsReadOnEveryCallAndTheServerPathChecksAgainBeforeTheManager(t *testing.T) {
	l := newLocEnv(t)
	comp := &computerFake{fakeBrowsers: newFake()}
	stub := &stubNodes{Service: l.nodes, remote: comp}
	stub.online.Store(true)
	n := l.node(l.owner.id, l.ws)
	var choose func()
	l.svc.account = func(ctx context.Context, user int64) (cliowner.Account, error) {
		if choose != nil {
			choose()
		}
		return testAccount(ctx, user)
	}
	l.svc.WithNodes(stub)
	if _, err := l.svc.Call(context.Background(), l.ws, l.owner.id, 1, "browser_tabs", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	choose = func() { l.choose(n) }
	if _, err := l.svc.Call(context.Background(), l.ws, l.owner.id, 1, "browser_tabs", json.RawMessage(`{}`)); refusalCode(err) != apierr.CodeBrowserOnComputer {
		t.Fatalf("a choice committed while the account resolved: %v", err)
	}
	choose = nil
	if _, err := l.svc.Call(context.Background(), l.ws, l.owner.id, 1, "browser_tabs", json.RawMessage(`{}`)); err != nil || comp.did.Load() != 1 {
		t.Fatalf("the next call goes to the computer: %v, %d", err, comp.did.Load())
	}
	l.b.mu.Lock()
	served := len(l.b.actions)
	l.b.mu.Unlock()
	if served != 1 {
		t.Fatalf("the server's manager ran %d actions, want only the first", served)
	}
}

func TestAServerResultIsDroppedWhenAComputerIsChosenMeanwhile(t *testing.T) {
	l := newLocEnv(t)
	stub := &stubNodes{Service: l.nodes, remote: &computerFake{fakeBrowsers: newFake()}}
	stub.online.Store(true)
	l.svc.WithNodes(stub)
	n := l.node(l.owner.id, l.ws)
	svc := New(&choosingBrowsers{fakeBrowsers: l.b, choose: func() { l.choose(n) }}, nil, testAccount).WithNodes(stub)
	if _, err := svc.Call(context.Background(), l.ws, l.owner.id, 1, "browser_tabs", json.RawMessage(`{}`)); refusalCode(err) != apierr.CodeBrowserOnComputer {
		t.Fatalf("the server's payload was released: %v", err)
	}
}

type choosingBrowsers struct {
	*fakeBrowsers
	choose func()
}

func (c *choosingBrowsers) Do(ctx context.Context, a cliowner.Account, act browser.Action, o ...browser.StartOption) (browser.Result, error) {
	c.choose()
	return c.fakeBrowsers.Do(ctx, a, act, o...)
}

func TestTheStartReplyComesFromTheComputerItStartedOn(t *testing.T) {
	d := newDispatchEnv(t)
	d.comp.onStart = func() {
		if err := d.nodes.ChooseBrowserServer(context.Background(), d.owner.id); err != nil {
			t.Error(err)
		}
	}
	rec := d.owner.do(http.MethodPost, base+"/start", map[string]string{"browser": "personal"})
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if d.comp.statusN.Load() != 1 {
		t.Fatalf("the reply was read from %d places on the computer", d.comp.statusN.Load())
	}
	d.serverQuiet(t)
}

func TestChoosingDoesNotContactTheComputer(t *testing.T) {
	l := newLocEnv(t)
	comp := &computerFake{fakeBrowsers: newFake()}
	stub := &stubNodes{Service: l.nodes, remote: comp}
	stub.online.Store(true)
	l.svc.WithNodes(stub)
	l.choose(l.node(l.owner.id, l.ws))
	if comp.statusN.Load() != 0 || stub.remotes.Load() != 0 {
		t.Fatal("the reply to the choice contacted the computer")
	}
	rec := l.put(l.owner, `{"node_id":null}`)
	if rec.Code != http.StatusOK || comp.statusN.Load() != 0 {
		t.Fatalf("the move back: %d %s", rec.Code, rec.Body)
	}
}

type failingNodes struct{ *stubNodes }

func (failingNodes) BrowserNode(context.Context, int64, int64) (browser.Computer, bool, error) {
	return browser.Computer{}, false, errors.New("the database is gone")
}

func TestAFailedChoiceReadWithComputersOnIsNeverTheServer(t *testing.T) {
	d := newDispatchEnv(t)
	d.svc.WithNodes(failingNodes{d.stub})
	for _, path := range []string{"/start", "/stop"} {
		if rec := d.owner.do(http.MethodPost, base+path, map[string]string{"browser": "personal"}); rec.Code != http.StatusInternalServerError {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	if _, err := d.call("browser_tabs", `{}`); !refusedWith(err, http.StatusInternalServerError, "") {
		t.Errorf("a tool: %v", err)
	}
	d.serverQuiet(t)
	if d.comp.did.Load() != 0 || d.comp.starts.Load() != 0 {
		t.Fatal("the computer was reached")
	}
}

func TestAServerStatusIsDroppedWhenAComputerIsChosenMeanwhile(t *testing.T) {
	l := newLocEnv(t)
	stub := &stubNodes{Service: l.nodes, remote: &computerFake{fakeBrowsers: newFake()}}
	stub.online.Store(true)
	n := l.node(l.owner.id, l.ws)
	svc := New(&choosingStatus{fakeBrowsers: l.b, choose: func() { l.choose(n) }}, nil, testAccount).WithNodes(stub)
	st, err := svc.status(context.Background(), l.owner.id)
	if err != nil || st.Enabled || st.ReasonCode != apierr.CodeBrowserOnComputer || len(st.Browsers) != 0 {
		t.Fatalf("the server's status was released: %+v %v", st, err)
	}
}

type choosingStatus struct {
	*fakeBrowsers
	choose func()
}

func (c *choosingStatus) Status(ctx context.Context, a cliowner.Account) (map[browser.Kind]browser.State, error) {
	c.choose()
	return c.fakeBrowsers.Status(ctx, a)
}

type brokenRemote struct{ *stubNodes }

func (brokenRemote) BrowserRemote(context.Context, int64, int64, int64) (browser.Browsers, error) {
	return nil, apierr.New(http.StatusServiceUnavailable, apierr.CodeBrowserNodeOffline, "gone")
}

func TestStatusOfAComputerWhoseTunnelJustWentIsAnswered(t *testing.T) {
	d := newDispatchEnv(t)
	d.svc.WithNodes(brokenRemote{d.stub})
	if st := decode[Status](t, d.owner.do(http.MethodGet, base, nil)); st.Enabled || st.ReasonCode != apierr.CodeBrowserNodeOffline {
		t.Fatalf("%+v", st)
	}
	d.serverQuiet(t)
}

func TestAComputerIsTheBoundaryInSingleUserMode(t *testing.T) {
	d := newDispatchEnv(t)
	d.svc.usable = func(context.Context, int64) error { return cliaccounts.ErrNoBoundary }
	if st := decode[Status](t, d.owner.do(http.MethodGet, base, nil)); !st.Enabled || st.Location.Kind != browser.OnComputer {
		t.Fatalf("%+v", st)
	}
}

type choosingStop struct {
	*fakeBrowsers
	choose func()
}

func (c *choosingStop) Stop(ctx context.Context, a cliowner.Account, k browser.Kind) error {
	c.choose()
	return c.fakeBrowsers.Stop(ctx, a, k)
}

func TestAServerStopIsAnsweredAsMovedWhenAComputerIsChosenMeanwhile(t *testing.T) {
	l := newLocEnv(t)
	stub := &stubNodes{Service: l.nodes, remote: &computerFake{fakeBrowsers: newFake()}}
	stub.online.Store(true)
	n := l.node(l.owner.id, l.ws)
	l.svc.b = &choosingStop{fakeBrowsers: l.b, choose: func() { l.choose(n) }}
	l.svc.WithNodes(stub)
	if rec := l.owner.do(http.MethodPost, base+"/stop", map[string]string{"browser": "personal"}); rec.Code != http.StatusConflict || codeOf(t, rec) != "browser_on_computer" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func (c *computerFake) isRunning(user int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.running[user][browser.Personal]
}

func TestAStopBoundToAnotherPlaceThanTheChosenOneStopsNothing(t *testing.T) {
	d := newDispatchEnv(t)
	if rec := d.owner.do(http.MethodPost, base+"/start", map[string]string{"browser": "personal"}); rec.Code != http.StatusOK {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	other := d.node + 1000
	for name, where := range map[string]map[string]any{
		"the server":         {"kind": "server"},
		"another computer":   {"kind": "computer", "node_id": other},
		"a computer unnamed": {"kind": "computer"},
	} {
		rec := d.owner.do(http.MethodPost, base+"/stop", map[string]any{"browser": "personal", "where": where})
		if rec.Code != http.StatusConflict || codeOf(t, rec) != "browser_location_changed" {
			t.Errorf("%s: %d %s, want 409 browser_location_changed", name, rec.Code, rec.Body)
		}
		if !d.comp.isRunning(d.owner.id) {
			t.Fatalf("%s: the computer's browser was stopped", name)
		}
	}
	d.serverQuiet(t)
	rec := d.owner.do(http.MethodPost, base+"/stop", map[string]any{"browser": "personal", "where": map[string]any{"kind": "computer", "node_id": d.node}})
	if rec.Code != http.StatusNoContent || d.comp.isRunning(d.owner.id) {
		t.Fatalf("stop of the chosen computer: %d %s", rec.Code, rec.Body)
	}
}

func TestAStartBoundToAnotherPlaceThanTheChosenOneStartsNothing(t *testing.T) {
	d := newDispatchEnv(t)
	rec := d.owner.do(http.MethodPost, base+"/start", map[string]any{"browser": "personal", "where": map[string]any{"kind": "server"}})
	if rec.Code != http.StatusConflict || codeOf(t, rec) != "browser_location_changed" {
		t.Fatalf("%d %s, want 409 browser_location_changed", rec.Code, rec.Body)
	}
	if d.comp.starts.Load() != 0 {
		t.Fatal("the computer's browser was started")
	}
	d.serverQuiet(t)
}

func TestAStopBoundToTheServerIsRefusedOnceAComputerIsChosen(t *testing.T) {
	l := newLocEnv(t)
	l.b.set(l.owner.id, browser.Personal, true)
	n := l.node(l.owner.id, l.ws)
	stub := &stubNodes{Service: l.nodes, remote: &computerFake{fakeBrowsers: newFake()}}
	stub.online.Store(true)
	l.svc.WithNodes(stub)
	where := map[string]any{"kind": "server"}
	if rec := l.owner.do(http.MethodPost, base+"/stop", map[string]any{"browser": "personal", "where": map[string]any{"kind": "computer", "node_id": n}}); rec.Code != http.StatusConflict || codeOf(t, rec) != "browser_location_changed" {
		t.Fatalf("a computer expected on a server: %d %s", rec.Code, rec.Body)
	}
	if !l.anyRunning() {
		t.Fatal("the server's browser was stopped by a request bound to a computer")
	}
	l.choose(n)
	if rec := l.owner.do(http.MethodPost, base+"/stop", map[string]any{"browser": "personal", "where": where}); rec.Code != http.StatusConflict || codeOf(t, rec) != "browser_location_changed" {
		t.Fatalf("the server expected once a computer is chosen: %d %s", rec.Code, rec.Body)
	}
	if !l.anyRunning() {
		t.Fatal("the server's browser was stopped")
	}
}

func TestAStopWithAnUnknownPlaceKindIsABadRequest(t *testing.T) {
	d := newDispatchEnv(t)
	rec := d.owner.do(http.MethodPost, base+"/stop", map[string]any{"browser": "personal", "where": map[string]any{"kind": "moon"}})
	if rec.Code != http.StatusBadRequest || codeOf(t, rec) != "bad_request" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}
