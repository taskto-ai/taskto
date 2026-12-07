package nodes

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliowner"
)

const nodeTestIdentity = "0123456789abcdef0123456789abcdef"

type countedBrowsers struct {
	browser.Browsers
	calls    atomic.Int32
	personal bool
	testing  bool
}

func (c *countedBrowsers) Availability(context.Context) map[browser.Kind]bool {
	return map[browser.Kind]bool{browser.Personal: c.personal, browser.Testing: c.testing}
}

func (c *countedBrowsers) Status(context.Context, cliowner.Account) (map[browser.Kind]browser.State, error) {
	c.calls.Add(1)
	return map[browser.Kind]browser.State{
		browser.Personal: {Available: c.personal},
		browser.Testing:  {Available: c.testing},
	}, nil
}

type factoryProbe struct {
	built, stopped atomic.Int32
	got            NodeBrowserSpec
	stop           func()
}

func (p *factoryProbe) factory(b browser.Browsers) NodeBrowserFactory {
	return func(spec NodeBrowserSpec) (browser.Browsers, func(), error) {
		p.built.Add(1)
		p.got = spec
		stop := func() { p.stopped.Add(1) }
		if p.stop != nil {
			stop = p.stop
		}
		return b, stop, nil
	}
}

func serveOptions(t *testing.T, opts NodeOptions) (nodeLink, context.CancelFunc) {
	t.Helper()
	gate, node := tcpPair(t)
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() { ended <- opts.serve(ctx, node) }()
	framed := newGateHarness(t, gate).tunnel(1)
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	transport := &http.Transport{Protocols: protocols, DialContext: func(context.Context, string, string) (net.Conn, error) { return framed, nil }}
	dialCtx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	client, err := transport.NewClientConn(dialCtx, "http", "node:80")
	if err != nil {
		t.Fatal(err)
	}
	return nodeLink{client: client, conn: gate, ended: ended}, cancel
}

func (l nodeLink) doWith(t *testing.T, method, path, body string, headers map[string]string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, "http://node"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := l.client.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(data)
}

func waitEnded(t *testing.T, ended <-chan error) error {
	t.Helper()
	select {
	case err := <-ended:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("the node kept serving")
		return nil
	}
}

func TestNodeServesTheBrowserOnlyOverTheLinkForThePairedAccount(t *testing.T) {
	b := &countedBrowsers{personal: true, testing: true}
	probe := &factoryProbe{}
	opts := NodeOptions{Account: cliowner.Account{User: 7, Identity: nodeTestIdentity}, Browsers: probe.factory(b), Display: func() ([]string, error) { return nil, nil }}
	link, _ := serveOptions(t, opts)
	paired := map[string]string{"X-Taskto-Identity": nodeTestIdentity}
	if status, _ := link.doWith(t, http.MethodGet, "/health", "", nil); status != http.StatusNotFound {
		t.Fatalf("health without the identity %d", status)
	}
	if status, _ := link.doWith(t, http.MethodGet, "/health", "", paired); status != http.StatusOK {
		t.Fatalf("health %d", status)
	}
	if status, body := link.doWith(t, http.MethodGet, "/browser/users/7", "", paired); status != http.StatusOK || !strings.Contains(body, `"personal"`) {
		t.Fatalf("%d %s", status, body)
	}
	for _, tc := range []struct {
		method, path string
		headers      map[string]string
	}{
		{http.MethodGet, "/browser/users/8", paired},
		{http.MethodGet, "/browser/users/7", nil},
		{http.MethodGet, "/browser/users/7/live", paired},
		{http.MethodPost, "/browser/users/7/forget", paired},
		{http.MethodGet, "/browser/available", paired},
	} {
		if status, _ := link.doWith(t, tc.method, tc.path, "{}", tc.headers); status != http.StatusNotFound && status != http.StatusMethodNotAllowed {
			t.Errorf("%s %s: %d", tc.method, tc.path, status)
		}
	}
	if n := b.calls.Load(); n != 1 {
		t.Fatalf("the manager was called %d times", n)
	}
}

func TestNodeServesNoBrowserWithoutAFactoryAndAValidAccount(t *testing.T) {
	for name, opts := range map[string]NodeOptions{
		"no factory":       {Account: cliowner.Account{User: 7, Identity: nodeTestIdentity}},
		"no account":       {Browsers: (&factoryProbe{}).factory(&countedBrowsers{})},
		"a short identity": {Account: cliowner.Account{User: 7, Identity: "short"}, Browsers: (&factoryProbe{}).factory(&countedBrowsers{})},
	} {
		link, _ := serveOptions(t, opts)
		if status, _ := link.doWith(t, http.MethodGet, "/browser/users/7", "", map[string]string{"X-Taskto-Identity": nodeTestIdentity}); status != http.StatusNotFound {
			t.Errorf("%s: %d", name, status)
		}
	}
}

func TestNodeBrowserStatusSaysWhyAnUnavailableBrowserIs(t *testing.T) {
	probe := &factoryProbe{}
	for name, tc := range map[string]struct {
		b       *countedBrowsers
		display func() ([]string, error)
		want    map[string]string
	}{
		"no display":          {&countedBrowsers{testing: true}, func() ([]string, error) { return nil, ErrNoDisplay }, map[string]string{"personal": "no_display"}},
		"no chrome":           {&countedBrowsers{}, func() ([]string, error) { return nil, nil }, map[string]string{"personal": "no_chrome", "testing": "no_chrome"}},
		"a display, a chrome": {&countedBrowsers{testing: true, personal: true}, func() ([]string, error) { return nil, nil }, nil},
	} {
		link, _ := serveOptions(t, NodeOptions{Account: cliowner.Account{User: 7, Identity: nodeTestIdentity}, Browsers: probe.factory(tc.b), Display: tc.display})
		_, body := link.doWith(t, http.MethodGet, "/browser/users/7", "", map[string]string{"X-Taskto-Identity": nodeTestIdentity})
		for kind, why := range tc.want {
			if !strings.Contains(body, `"`+kind+`":{`) || !strings.Contains(body, why) {
				t.Errorf("%s: %s", name, body)
			}
		}
		if tc.want == nil && strings.Contains(body, "reason") {
			t.Errorf("%s: %s", name, body)
		}
	}
}

func TestNodeBrowserStatusKeepsWhyNoChromeWasFound(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "chromium"), []byte("#!/bin/sh\n"), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(bin, "chromium"), 0o777); err != nil {
		t.Fatal(err)
	}
	probe := &factoryProbe{}
	for name, tc := range map[string]struct {
		path   string
		chrome string
		want   string
	}{
		"a program others can change": {bin, "", `"detail":"writable"`},
		"nothing on the path":         {t.TempDir(), "", `"detail":"not_found"`},
		"a chosen program":            {t.TempDir(), "/opt/chrome/chrome", ""},
	} {
		t.Setenv("PATH", tc.path)
		link, _ := serveOptions(t, NodeOptions{Account: cliowner.Account{User: 7, Identity: nodeTestIdentity}, Chrome: tc.chrome, Browsers: probe.factory(&countedBrowsers{}), Display: func() ([]string, error) { return nil, nil }})
		_, body := link.doWith(t, http.MethodGet, "/browser/users/7", "", map[string]string{"X-Taskto-Identity": nodeTestIdentity, "X-Taskto-Accept-Detail": "1"})
		if _, older := link.doWith(t, http.MethodGet, "/browser/users/7", "", map[string]string{"X-Taskto-Identity": nodeTestIdentity}); strings.Contains(older, "detail") || !strings.Contains(older, `"reason":"no_chrome"`) {
			t.Errorf("%s: a server that did not ask got %s", name, older)
		}
		if !strings.Contains(body, `"reason":"no_chrome"`) || (tc.want != "" && !strings.Contains(body, tc.want)) || (tc.want == "" && strings.Contains(body, "detail")) {
			t.Errorf("%s: %s", name, body)
		}
		if strings.Contains(body, bin) {
			t.Errorf("%s: a path left the node: %s", name, body)
		}
	}
}

func TestOptionsReachTheFactoryOnlyFromTheFlags(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, tc := range []struct {
		chrome string
		lan    bool
	}{{"", false}, {"/opt/chrome/chrome", true}} {
		probe := &factoryProbe{}
		opts := NodeOptions{Account: cliowner.Account{User: 7, Identity: nodeTestIdentity}, State: "/state", Chrome: tc.chrome, AllowLAN: tc.lan, Browsers: probe.factory(&countedBrowsers{})}
		link, _ := serveOptions(t, opts)
		for _, body := range []string{`{"browser":"personal","allow_lan":true}`, `{"browser":"personal","chrome":"/bin/sh"}`} {
			if status, _ := link.doWith(t, http.MethodPost, "/browser/users/7/start", body, map[string]string{"X-Taskto-Identity": nodeTestIdentity}); status != http.StatusBadRequest {
				t.Errorf("%s: %d", body, status)
			}
		}
		got := probe.got
		if got.Host == nil || got.Host.Chrome != tc.chrome || got.Filter.AllowLAN != tc.lan || got.Host.Display == nil || got.Host.State != "/state" || !got.Host.Filtered {
			t.Errorf("%+v got %+v", tc, got)
		}
	}
}

func TestNodeBrowserOptionsNeedAHost(t *testing.T) {
	for name, opts := range map[string]NodeOptions{
		"chrome without a host":   {Account: cliowner.Account{User: 7, Identity: nodeTestIdentity}, Chrome: "/opt/chrome"},
		"the lan without a host":  {Account: cliowner.Account{User: 7, Identity: nodeTestIdentity}, AllowLAN: true},
		"chrome without account":  {Chrome: "/opt/chrome", Browsers: (&factoryProbe{}).factory(&countedBrowsers{})},
		"the lan without account": {AllowLAN: true, Browsers: (&factoryProbe{}).factory(&countedBrowsers{})},
	} {
		gate, node := tcpPair(t)
		err := opts.serve(t.Context(), node)
		if !errors.Is(err, errNodeBrowserHost) {
			t.Errorf("%s: %v", name, err)
		}
		_ = gate.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, err := gate.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
			t.Errorf("%s: the link is still open", name)
		}
	}
}

func TestBrowsersCloseWhenTheLinkEnds(t *testing.T) {
	probe := &factoryProbe{}
	link, _ := serveOptions(t, NodeOptions{Account: cliowner.Account{User: 7, Identity: nodeTestIdentity}, Browsers: probe.factory(&countedBrowsers{})})
	if probe.stopped.Load() != 0 {
		t.Fatal("stopped while serving")
	}
	_ = link.conn.Close()
	_ = waitEnded(t, link.ended)
	if probe.stopped.Load() != 1 {
		t.Fatalf("stopped %d times", probe.stopped.Load())
	}
}

func TestBrowsersCloseWhenTheNodeIsToldToStop(t *testing.T) {
	probe := &factoryProbe{}
	link, cancel := serveOptions(t, NodeOptions{Account: cliowner.Account{User: 7, Identity: nodeTestIdentity}, Browsers: probe.factory(&countedBrowsers{})})
	cancel()
	_ = waitEnded(t, link.ended)
	if probe.stopped.Load() != 1 {
		t.Fatalf("stopped %d times", probe.stopped.Load())
	}
}

func TestBrowsersCloseOnceWhenTheGateSaysTheComputerWasRemovedAndTheNodeStaysUp(t *testing.T) {
	probe := &factoryProbe{}
	link, cancel := serveOptions(t, NodeOptions{Account: cliowner.Account{User: 7, Identity: nodeTestIdentity}, Browsers: probe.factory(&countedBrowsers{})})
	writer := &linkWriter{conn: link.conn, limit: 5 * time.Second}
	if err := writer.write(frameStop, stopRevoked, nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for probe.stopped.Load() != 1 {
		if time.Now().After(deadline) {
			t.Fatalf("the browsers were stopped %d times", probe.stopped.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case err := <-link.ended:
		t.Fatalf("the node ended with the stop: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if err := writer.write(frameStop, stopRevoked, nil); err != nil {
		t.Fatal(err)
	}
	cancel()
	_ = waitEnded(t, link.ended)
	if probe.stopped.Load() != 1 {
		t.Fatalf("stopped %d times", probe.stopped.Load())
	}
}

func TestStopHookIsBounded(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	started := make(chan struct{})
	wait := make(chan time.Time)
	returned := make(chan struct{})
	go func() {
		runStopHook(func() { close(started); <-release }, wait)
		close(returned)
	}()
	<-started
	select {
	case <-returned:
		t.Fatal("returned before the limit while the hook still ran")
	case <-time.After(50 * time.Millisecond):
	}
	close(wait)
	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("a hook that does not end held the node")
	}
	runStopHook(nil, nil)
}

func TestBrowsersAreNotBuiltBeforeTheHandshake(t *testing.T) {
	uid, gid := testIdentity()
	if uid == 0 || gid == 0 {
		t.Skip("fixture requires an unprivileged identity")
	}
	node := newHandshakeNode(t)
	defer unix.Close(node.peer)
	if err := unix.SetsockoptInt(int(node.socket.Fd()), unix.SOL_SOCKET, unix.SO_PASSCRED, 0); err != nil {
		t.Fatal(err)
	}
	frame, err := gateIdentity{PID: 4242, UID: uid, GID: gid}.encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := node.writer.Write(frame); err != nil {
		t.Fatal(err)
	}
	_ = node.writer.Close()
	probe := &factoryProbe{}
	opts := NodeOptions{Account: cliowner.Account{User: 7, Identity: nodeTestIdentity}, Browsers: probe.factory(&countedBrowsers{})}
	own := gateIdentity{PID: testPID(os.Getpid()), UID: uid + 1000, GID: gid + 1000}
	if err := runNodeHandshakeWith(t.Context(), opts, node.socket, node.identity, own, time.Now().Add(time.Second)); err == nil {
		t.Fatal("the handshake should have failed")
	}
	if probe.built.Load() != 0 || probe.stopped.Load() != 0 {
		t.Fatalf("built %d, stopped %d", probe.built.Load(), probe.stopped.Load())
	}
}

func TestBrowsersCloseOnSIGTERMWhenTheNodeWatchesSignals(t *testing.T) {
	probe := &factoryProbe{}
	opts := NodeOptions{Account: cliowner.Account{User: 7, Identity: nodeTestIdentity}, Browsers: probe.factory(&countedBrowsers{}), watchSignals: true}
	link, _ := serveOptions(t, opts)
	if status, _ := link.doWith(t, http.MethodGet, "/health", "", map[string]string{"X-Taskto-Identity": nodeTestIdentity}); status != http.StatusOK {
		t.Fatalf("health %d", status)
	}
	if err := unix.Kill(os.Getpid(), unix.SIGTERM); err != nil {
		t.Fatal(err)
	}
	_ = waitEnded(t, link.ended)
	if probe.stopped.Load() != 1 {
		t.Fatalf("stopped %d times", probe.stopped.Load())
	}
}

func TestNodeEntryWatchesSignalsOnlyWhileServing(t *testing.T) {
	if (NodeOptions{}).watchSignals {
		t.Fatal("a zero options value watches signals")
	}
}

func TestAStopHookThatNeverEndsDoesNotHoldTheNode(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	probe := &factoryProbe{stop: func() { <-release }}
	link, _ := serveOptions(t, NodeOptions{Account: cliowner.Account{User: 7, Identity: nodeTestIdentity}, Browsers: probe.factory(&countedBrowsers{}), stopLimit: 200 * time.Millisecond})
	_ = link.conn.Close()
	_ = waitEnded(t, link.ended)
}

type availabilityProbe struct {
	browser.Browsers
	ctx chan context.Context
}

func (a availabilityProbe) Availability(ctx context.Context) map[browser.Kind]bool {
	a.ctx <- ctx
	return map[browser.Kind]bool{browser.Testing: true}
}

func TestTheReasonAsksTheManagerWithTheRequestContext(t *testing.T) {
	probe := availabilityProbe{ctx: make(chan context.Context, 1)}
	type key struct{}
	ctx, cancel := context.WithCancel(context.WithValue(t.Context(), key{}, "request"))
	cancel()
	reason := nodeReason(probe, func() ([]string, error) { return nil, ErrNoDisplay })
	if got := reason(ctx, browser.Personal); got != "no_display" {
		t.Fatalf("reason %q", got)
	}
	seen := <-probe.ctx
	if seen.Value(key{}) != "request" || seen.Err() == nil {
		t.Fatalf("the manager was asked with %v", seen)
	}
}

func TestNodeEntryTurnsSignalWatchingOn(t *testing.T) {
	var got NodeOptions
	accept := func(int, int, int, func() error, func()) (*os.File, *os.File, error) { return nil, nil, nil }
	run := func(_ context.Context, opts NodeOptions, _, _ *os.File, _ func() (gateIdentity, error), _ time.Time) error {
		got = opts
		return nil
	}
	if err := enterNode(accept, run, NodeOptions{Chrome: "/opt/chrome"}); err != nil {
		t.Fatal(err)
	}
	if !got.watchSignals || got.Chrome != "/opt/chrome" {
		t.Fatalf("%+v", got)
	}
}

func TestTheStopLimitStartsWhenTheLinkEnds(t *testing.T) {
	var finished atomic.Bool
	probe := &factoryProbe{stop: func() {
		time.Sleep(100 * time.Millisecond)
		finished.Store(true)
	}}
	link, _ := serveOptions(t, NodeOptions{Account: cliowner.Account{User: 7, Identity: nodeTestIdentity}, Browsers: probe.factory(&countedBrowsers{}), stopLimit: 300 * time.Millisecond})
	time.Sleep(500 * time.Millisecond)
	_ = link.conn.Close()
	_ = waitEnded(t, link.ended)
	if !finished.Load() {
		t.Fatal("the node left before its browsers were closed, as the limit had run while it served")
	}
}

func TestTheNodeGivesItsBrowserHostTheStateItHolds(t *testing.T) {
	dir := t.TempDir()
	held, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = held.Close() })
	probe := &factoryProbe{}
	opts := NodeOptions{Account: cliowner.Account{User: 7, Identity: nodeTestIdentity}, State: dir, StateRoot: held, Browsers: probe.factory(&countedBrowsers{})}
	link, _ := serveOptions(t, opts)
	if status, _ := link.doWith(t, http.MethodGet, "/health", "", map[string]string{"X-Taskto-Identity": nodeTestIdentity}); status != http.StatusOK {
		t.Fatalf("health %d", status)
	}
	if probe.got.Host == nil || probe.got.Host.StateRoot != held || probe.got.Host.State != dir {
		t.Fatalf("the host reopens the state by its path: %+v", probe.got.Host)
	}
}
