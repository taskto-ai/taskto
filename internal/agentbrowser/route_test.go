package agentbrowser

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/nodes"
	"taskto.ai/taskto/internal/serverkey"
)

const routeUID = 4242

type eventLog struct {
	mu     sync.Mutex
	events []string
}

func (l *eventLog) add(e string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, e)
}

func (l *eventLog) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.events...)
}

func (l *eventLog) count(prefix string) int {
	n := 0
	for _, e := range l.all() {
		if strings.HasPrefix(e, prefix) {
			n++
		}
	}
	return n
}

func secretOf(opts []browser.StartOption) []byte {
	for _, opt := range opts {
		v := reflect.New(reflect.TypeOf(opt).In(0).Elem())
		reflect.ValueOf(opt).Call([]reflect.Value{v})
		if b := v.Elem().FieldByName("secret").Bytes(); b != nil {
			return append([]byte(nil), b...)
		}
	}
	return nil
}

type simRoute struct{ fp [sha256.Size]byte }

type routeFake struct {
	*fakeBrowsers
	log      *eventLog
	mu2      sync.Mutex
	sessions map[int64]*simRoute
	secrets  map[int64][][]byte
	uidErr   error
	uidCalls int
	stopErr  error
	hold     chan struct{}
	entered  chan struct{}
	created  int

	stopHold    chan struct{}
	stopEntered chan struct{}

	onUID      func()
	afterStart func()
}

func newRouteFake(log *eventLog) *routeFake {
	return &routeFake{fakeBrowsers: newFake(), log: log, sessions: map[int64]*simRoute{}, secrets: map[int64][][]byte{}}
}

func (f *routeFake) RouteUID(context.Context, cliowner.Account) (int, error) {
	if f.onUID != nil {
		f.onUID()
	}
	f.mu2.Lock()
	defer f.mu2.Unlock()
	f.uidCalls++
	if f.uidErr != nil {
		return 0, f.uidErr
	}
	return routeUID, nil
}

func (f *routeFake) RouteSupported(context.Context) bool { return f.uidErr == nil }

func (f *routeFake) admit(user int64, opts []browser.StartOption, start bool) error {
	secret := secretOf(opts)
	var want *simRoute
	if secret != nil {
		want = &simRoute{fp: sha256.Sum256(secret)}
		f.secrets[user] = append(f.secrets[user], secret)
	}
	cur, running := f.sessions[user]
	same := running && ((cur == nil && want == nil) || (cur != nil && want != nil && cur.fp == want.fp))
	switch {
	case same:
		return nil
	case running && !start:
		return browser.ErrRouteChanged
	case !running && !start:
		return browser.ErrNotRunning
	}
	f.sessions[user] = want
	f.created++
	f.set(user, browser.Personal, true)
	return nil
}

func (f *routeFake) wait() {
	if f.hold == nil {
		return
	}
	f.entered <- struct{}{}
	<-f.hold
}

func (f *routeFake) Start(ctx context.Context, a cliowner.Account, kind browser.Kind, opts ...browser.StartOption) error {
	if kind != browser.Personal {
		f.log.add(fmt.Sprintf("start-%s routed=%v", kind, secretOf(opts) != nil))
		return f.fakeBrowsers.Start(ctx, a, kind, opts...)
	}
	f.wait()
	f.mu2.Lock()
	defer f.mu2.Unlock()
	f.log.add(fmt.Sprintf("start-personal routed=%v", secretOf(opts) != nil))
	err := f.admit(a.User, opts, true)
	if f.afterStart != nil {
		f.afterStart()
	}
	return err
}

func (f *routeFake) Do(ctx context.Context, a cliowner.Account, act browser.Action, opts ...browser.StartOption) (browser.Result, error) {
	if act.Op == browser.OpLogins {
		return f.fakeBrowsers.Do(ctx, a, act, opts...)
	}
	if act.Browser != browser.Personal {
		f.log.add(fmt.Sprintf("do-%s routed=%v", act.Browser, secretOf(opts) != nil))
		return f.fakeBrowsers.Do(ctx, a, act, opts...)
	}
	f.wait()
	f.mu2.Lock()
	defer f.mu2.Unlock()
	f.log.add(fmt.Sprintf("do-%s routed=%v", act.Op, secretOf(opts) != nil))
	err := f.admit(a.User, opts, act.Op != browser.OpTabs)
	if errors.Is(err, browser.ErrNotRunning) && act.Op == browser.OpTabs {
		return browser.Result{Tabs: []browser.Tab{}}, nil
	}
	if err != nil {
		return browser.Result{}, err
	}
	return browser.Result{Tabs: []browser.Tab{{ID: "T1"}}, Tab: &browser.Tab{ID: "T1"}}, nil
}

func (f *routeFake) OpenLive(_ context.Context, a cliowner.Account, opts ...browser.StartOption) (io.ReadWriteCloser, error) {
	f.mu2.Lock()
	defer f.mu2.Unlock()
	f.log.add(fmt.Sprintf("live routed=%v", secretOf(opts) != nil))
	if err := f.admit(a.User, opts, false); err != nil {
		return nil, err
	}
	return nopLive{}, nil
}

type nopLive struct{}

func (nopLive) Read([]byte) (int, error)    { return 0, io.EOF }
func (nopLive) Write(p []byte) (int, error) { return len(p), nil }
func (nopLive) Close() error                { return nil }

func (f *routeFake) Stop(_ context.Context, a cliowner.Account, kind browser.Kind) error {
	f.mu2.Lock()
	f.log.add(fmt.Sprintf("stop-%s", kind))
	if f.stopErr != nil {
		f.mu2.Unlock()
		return f.stopErr
	}
	if kind == browser.Personal {
		delete(f.sessions, a.User)
	}
	f.set(a.User, kind, false)
	hold := f.stopHold
	f.mu2.Unlock()
	if hold != nil && kind == browser.Personal {
		f.stopEntered <- struct{}{}
		<-hold
	}
	return nil
}

func (f *routeFake) running(user int64) (*simRoute, bool) {
	f.mu2.Lock()
	defer f.mu2.Unlock()
	s, ok := f.sessions[user]
	return s, ok
}

type routeNodes struct {
	*nodes.Service
	log        *eventLog
	mu         sync.Mutex
	online     bool
	home       bool
	bridge     bool
	readErr    error
	grantErr   error
	pauseFirst bool
	grantsSeen int
	second     chan struct{}
}

func (r *routeNodes) BrowserRoute(ctx context.Context, user int64) (browser.RouteChoice, error) {
	r.mu.Lock()
	err, online, home := r.readErr, r.online, r.home
	r.mu.Unlock()
	if err != nil {
		return browser.RouteChoice{}, err
	}
	c, err := r.Service.BrowserRoute(ctx, user)
	if err == nil && c.Chosen && c.Live {
		c.Online = online
		c.HomeConnection = online && home
	}
	return c, err
}

func (r *routeNodes) CanRoute(int64, int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.bridge || (r.online && !r.home) {
		return browser.ErrRouteUnavailable
	}
	return nil
}

func (r *routeNodes) HomeReady() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.bridge
}

func (r *routeNodes) BrowserRouteGrant(ctx context.Context, user, node int64, uid uint32, renew bool) (browser.RouteGrant, error) {
	r.mu.Lock()
	err := r.grantErr
	r.mu.Unlock()
	r.log.add(fmt.Sprintf("grant renew=%v uid=%d", renew, uid))
	if err != nil {
		return browser.RouteGrant{}, err
	}
	g, err := r.Service.BrowserRouteGrant(ctx, user, node, uid, renew)
	r.mu.Lock()
	r.grantsSeen++
	if r.grantsSeen == 2 && r.second != nil {
		close(r.second)
	}
	pause := r.pauseFirst && g.Secret != nil
	r.mu.Unlock()
	if pause {
		select {
		case <-r.second:
		case <-time.After(300 * time.Millisecond):
		}
	}
	return g, err
}

func (r *routeNodes) ClearBrowserRoute(ctx context.Context, user int64) error {
	r.log.add("clear")
	return r.Service.ClearBrowserRoute(ctx, user)
}

func (r *routeNodes) ClearBrowserRouteIn(ctx context.Context, tx *sql.Tx, user int64) error {
	r.log.add("clear")
	return r.Service.ClearBrowserRouteIn(ctx, tx, user)
}

func (r *routeNodes) RestoreBrowserRoute(ctx context.Context, user, node int64) error {
	r.log.add("restore")
	return r.Service.RestoreBrowserRoute(ctx, user, node)
}

func (r *routeNodes) RevokeHome(user int64) {
	r.log.add(fmt.Sprintf("revoke user=%d", user))
	r.Service.RevokeHome(user)
}

type routeEnv struct {
	*locEnv
	rf  *routeFake
	rn  *routeNodes
	log *eventLog
}

func newRouteEnv(t *testing.T, wired bool) *routeEnv {
	t.Helper()
	return newRouteEnvWith(t, func(svc *Service, rn *routeNodes, _ *sql.DB) {
		if wired {
			svc.WithRoutes(rn)
		}
	})
}

func newRouteEnvWith(t *testing.T, wire func(svc *Service, rn *routeNodes, sqlDB *sql.DB)) *routeEnv {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	sqlDB, err := db.Open(ctx, dir+"/"+db.FileName)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	key, err := serverkey.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	log := &eventLog{}
	rf := newRouteFake(log)
	ns := nodes.New(sqlDB, key)
	t.Cleanup(func() { _ = ns.Close() })
	rn := &routeNodes{Service: ns, log: log, online: true, home: true, bridge: true}
	svc := New(rf, nil, testAccount).WithLocations(ns)
	wire(svc, rn, sqlDB)
	e := &env{t: t, db: sqlDB, b: rf.fakeBrowsers, svc: svc}
	mux := http.NewServeMux()
	a := auth.New(sqlDB, auth.Options{HashParams: auth.Params{Memory: 64, Time: 1, Threads: 1}, SetupToken: setupToken, InsecureCookies: true, Key: key})
	a.Routes(mux)
	svc.Routes(mux, a)
	e.h = mux
	l := &locEnv{env: e, nodes: ns, key: key}
	l.owner, l.member = e.setup()
	return &routeEnv{locEnv: l, rf: rf, rn: rn, log: log}
}

const routePath = base + "/route"

func (r *routeEnv) putRoute(c *client, body string, header ...string) *httptest.ResponseRecorder {
	r.t.Helper()
	req := httptest.NewRequest(http.MethodPut, routePath, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	if c.cookie != nil {
		req.AddCookie(c.cookie)
	}
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	return rec
}

func (r *routeEnv) enable(c *client, node int64) *httptest.ResponseRecorder {
	r.t.Helper()
	return r.putRoute(c, choosing(node, pw(password)))
}

func (r *routeEnv) routeRows() int {
	return r.count(`SELECT count(*) FROM browser_routes`)
}

func (r *routeEnv) routeEvents() int {
	return r.count(`SELECT count(*) FROM audit_events WHERE action='browser_route_changed'`)
}

func (r *routeEnv) untouchedRoute() {
	r.t.Helper()
	if r.routeRows() != 0 || r.routeEvents() != 0 {
		r.t.Fatal("a refused request left a route or an audit event")
	}
	if n := r.log.count("stop-"); n != 0 {
		r.t.Fatalf("a refused request stopped the browser %d times", n)
	}
	if n := r.log.count("revoke"); n != 0 {
		r.t.Fatalf("a refused request revoked a grant %d times", n)
	}
}

func (r *routeEnv) start(c *client) *httptest.ResponseRecorder {
	return c.do(http.MethodPost, base+"/start", map[string]string{"browser": "personal"})
}

func (r *routeEnv) tool(user int64, name, args string) (any, error) {
	return r.svc.Call(context.Background(), r.ws, user, 1, name, json.RawMessage(args))
}

func routedStart(t *testing.T, r *routeEnv) {
	t.Helper()
	if rec := r.start(r.owner); rec.Code != http.StatusOK {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
}

func TestWithoutRoutesNothingChanges(t *testing.T) {
	r := newRouteEnv(t, false)
	n := r.node(r.owner.id, r.ws)
	if rec := r.enable(r.owner, n); rec.Code == http.StatusOK {
		t.Fatalf("the route exists with no routes wired: %d %s", rec.Code, rec.Body)
	}
	r.untouchedRoute()
	routedStart(t, r)
	if got := r.log.all(); len(got) != 1 || got[0] != "start-personal routed=false" {
		t.Fatalf("calls %v", got)
	}
	if st := decode[map[string]any](t, r.owner.do(http.MethodGet, base, nil)); st["route"] != nil {
		t.Fatalf("a route in the status with none wired: %v", st["route"])
	}
}

func TestNoRowStartsDirectWithNoGrantAndNoQuestionToTheWorker(t *testing.T) {
	r := newRouteEnv(t, true)
	routedStart(t, r)
	if _, err := r.tool(r.owner.id, "browser_open", `{"url":"https://example.com"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := r.tool(r.owner.id, "browser_tabs", `{}`); err != nil {
		t.Fatal(err)
	}
	if r.log.count("grant") != 0 || r.rf.uidCalls != 0 {
		t.Fatalf("a person with no route was asked for a grant or a uid: %v, %d", r.log.all(), r.rf.uidCalls)
	}
	for _, e := range r.log.all() {
		if strings.Contains(e, "routed=true") {
			t.Fatalf("a direct person got a route: %s", e)
		}
	}
}

func TestTheRouteRefusesWhatIsNotAPlainChoice(t *testing.T) {
	r := newRouteEnv(t, true)
	n := r.node(r.owner.id, r.ws)
	id := fmt.Sprint(n)
	for name, body := range map[string]string{
		"nothing":              ``,
		"no node_id":           `{` + pw(password) + `}`,
		"null with a password": `{"node_id":null,` + pw(password) + `}`,
		"an unknown field":     `{"node_id":null,"allow_lan":true}`,
		"trailing data":        `{"node_id":null}{}`,
		"a duplicate":          `{"node_id":` + id + `,"node_id":` + id + `,` + pw(password) + `}`,
		"a string":             `{"node_id":"` + id + `",` + pw(password) + `}`,
		"a null code":          choosing(n, pw(password)+`,"code":null`),
		"a null password":      `{"node_id":` + id + `,"password":null}`,
	} {
		if rec := r.putRoute(r.owner, body); rec.Code != http.StatusBadRequest || codeOf(t, rec) != "invalid_json" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	for name, body := range map[string]string{"to a computer": choosing(n, pw(password)), "off": `{"node_id":null}`} {
		rec := r.putRoute(r.owner, body, "Authorization", "Bearer "+auth.AccessTokenPrefix+"x")
		if rec.Code != http.StatusForbidden || codeOf(t, rec) != "token_refused" {
			t.Errorf("a token %s: %d %s", name, rec.Code, rec.Body)
		}
		if rec = r.putRoute(r.owner, body, "Sec-Fetch-Site", "cross-site"); rec.Code != http.StatusForbidden || codeOf(t, rec) != "cross_origin" {
			t.Errorf("cross-site %s: %d %s", name, rec.Code, rec.Body)
		}
	}
	r.untouchedRoute()
}

func TestEnablingNeedsThePasswordAndTheSecondStepAndAWrongOneChangesNothing(t *testing.T) {
	r := newRouteEnv(t, true)
	n := r.node(r.owner.id, r.ws)
	routedStart(t, r)
	for name, c := range map[string]struct {
		body string
		code string
	}{
		"no password":       {`{"node_id":` + fmt.Sprint(n) + `}`, "current_password_required"},
		"a wrong password":  {choosing(n, pw("fake-wrong-password")), "wrong_password"},
		"an empty password": {choosing(n, pw("")), "current_password_required"},
	} {
		rec := r.putRoute(r.owner, c.body)
		if codeOf(t, rec) != c.code {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	r.twoFactor()
	for name, body := range map[string]string{"no code": choosing(n, pw(password)), "a wrong code": choosing(n, pw(password)+`,"code":"000000"`)} {
		if rec := r.putRoute(r.owner, body); codeOf(t, rec) != "wrong_two_factor_code" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if r.routeRows() != 0 || r.routeEvents() != 0 || r.log.count("stop-") != 0 || r.log.count("revoke") != 0 {
		t.Fatalf("a refused request changed something: %v", r.log.all())
	}
	if _, running := r.rf.running(r.owner.id); !running {
		t.Fatal("a refused request stopped the browser")
	}
}

func TestTurningItOffAsksNothingAndWorksWithTheWorkerDown(t *testing.T) {
	r := newRouteEnv(t, true)
	n := r.node(r.owner.id, r.ws)
	if rec := r.enable(r.owner, n); rec.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", rec.Code, rec.Body)
	}
	r.rf.uidErr = fmt.Errorf("%w: down", browser.ErrUnreachable)
	r.rf.stopErr = fmt.Errorf("%w: down", browser.ErrUnreachable)
	rec := r.putRoute(r.owner, `{"node_id":null}`)
	if rec.Code != http.StatusOK || r.routeRows() != 0 || r.routeEvents() != 2 {
		t.Fatalf("off: %d %s, rows %d events %d", rec.Code, rec.Body, r.routeRows(), r.routeEvents())
	}
	got := r.log.all()
	clear, revoke := indexOf(got, "clear"), lastIndexOf(got, "revoke user=")
	if clear < 0 || revoke < clear {
		t.Fatalf("the database must change before the grant is revoked: %v", got)
	}
	if stop := lastIndexOf(got, "stop-personal"); stop < revoke {
		t.Fatalf("the worker must be asked to stop only after the grant is revoked: %v", got)
	}
	if again := r.putRoute(r.owner, `{"node_id":null}`); again.Code != http.StatusOK || r.routeEvents() != 2 {
		t.Fatalf("off again: %d, %d events", again.Code, r.routeEvents())
	}
}

func indexOf(all []string, prefix string) int {
	for i, e := range all {
		if strings.HasPrefix(e, prefix) {
			return i
		}
	}
	return -1
}

func lastIndexOf(all []string, prefix string) int {
	for i := len(all) - 1; i >= 0; i-- {
		if strings.HasPrefix(all[i], prefix) {
			return i
		}
	}
	return -1
}

func TestAnotherPersonCannotRouteThroughMyComputerOrUseMyRoute(t *testing.T) {
	r := newRouteEnv(t, true)
	mine := r.node(r.owner.id, r.ws)
	var first string
	for _, node := range []int64{mine, 9999} {
		rec := r.enable(r.member, node)
		if rec.Code != http.StatusNotFound || codeOf(t, rec) != "node_not_found" {
			t.Fatalf("node %d: %d %s", node, rec.Code, rec.Body)
		}
		if first == "" {
			first = rec.Body.String()
		} else if rec.Body.String() != first {
			t.Fatalf("another's node and a missing node answer differently: %s / %s", first, rec.Body)
		}
	}
	if rec := r.putRoute(r.member, choosing(mine, pw("fake-wrong-password"))); rec.Code != http.StatusNotFound {
		t.Fatalf("a wrong password for another's node: %d", rec.Code)
	}
	r.untouchedRoute()
	if rec := r.enable(r.owner, mine); rec.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", rec.Code, rec.Body)
	}
	if rec := r.start(r.member); rec.Code != http.StatusOK {
		t.Fatalf("the member's start: %d %s", rec.Code, rec.Body)
	}
	if rec := r.start(r.owner); rec.Code != http.StatusOK {
		t.Fatalf("the owner's start: %d %s", rec.Code, rec.Body)
	}
	if s, ok := r.rf.running(r.member.id); !ok || s != nil {
		t.Fatalf("the member's browser carries the owner's route: %+v %v", s, ok)
	}
	if s, ok := r.rf.running(r.owner.id); !ok || s == nil {
		t.Fatalf("the owner's browser has no route: %+v %v", s, ok)
	}
	for user, secrets := range r.rf.secrets {
		if user == r.member.id && len(secrets) != 0 {
			t.Fatal("the member's request carried a secret")
		}
	}
	if st := decode[Status](t, r.member.do(http.MethodGet, base, nil)); st.Route == nil || st.Route.State != browser.RouteDirect || st.Route.NodeID != 0 {
		t.Fatalf("the member's status %+v", st.Route)
	}
}

func TestOneRoutedComputerPerPersonAndTheSameOneAgainChangesNothing(t *testing.T) {
	r := newRouteEnv(t, true)
	a := r.node(r.owner.id, r.ws)
	b := r.node(r.owner.id, r.ws)
	if rec := r.enable(r.owner, a); rec.Code != http.StatusOK {
		t.Fatalf("a: %d %s", rec.Code, rec.Body)
	}
	stops := r.log.count("stop-")
	if rec := r.enable(r.owner, a); rec.Code != http.StatusOK || r.routeEvents() != 1 || r.log.count("stop-") != stops {
		t.Fatalf("the same again: %d, %d events, %d stops", rec.Code, r.routeEvents(), r.log.count("stop-"))
	}
	if rec := r.enable(r.owner, b); rec.Code != http.StatusOK {
		t.Fatalf("b: %d %s", rec.Code, rec.Body)
	}
	if r.routeRows() != 1 || r.routeEvents() != 2 {
		t.Fatalf("rows %d events %d", r.routeRows(), r.routeEvents())
	}
	if st := decode[Status](t, r.owner.do(http.MethodGet, base, nil)); st.Route == nil || st.Route.NodeID != b || st.Route.State != browser.RouteRouted || st.Route.Name != "laptop" || !st.Route.Available {
		t.Fatalf("status %+v", st.Route)
	}
}

func TestEnablingStopsTheDirectBrowserAndTheNextStartIsRouted(t *testing.T) {
	r := newRouteEnv(t, true)
	n := r.node(r.owner.id, r.ws)
	routedStart(t, r)
	if s, ok := r.rf.running(r.owner.id); !ok || s != nil {
		t.Fatal("the browser was not running direct")
	}
	if rec := r.enable(r.owner, n); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if _, ok := r.rf.running(r.owner.id); ok {
		t.Fatal("the direct browser survived enabling")
	}
	routedStart(t, r)
	if s, ok := r.rf.running(r.owner.id); !ok || s == nil {
		t.Fatal("the browser started after enabling is direct")
	}
	if r.rf.uidCalls < 2 {
		t.Fatalf("the worker's user was not asked for each grant: %d", r.rf.uidCalls)
	}
	if got := r.log.all(); !contains(got, fmt.Sprintf("grant renew=false uid=%d", routeUID)) {
		t.Fatalf("the grant is not for the worker's uid: %v", got)
	}
}

func contains(all []string, want string) bool {
	for _, e := range all {
		if e == want {
			return true
		}
	}
	return false
}

func TestEnablingWithTheWorkerGoneChangesNothingAndAStopThatFailsUndoesTheChoice(t *testing.T) {
	t.Run("the worker cannot route", func(t *testing.T) {
		r := newRouteEnv(t, true)
		n := r.node(r.owner.id, r.ws)
		r.rf.uidErr = browser.ErrRouteUnavailable
		rec := r.enable(r.owner, n)
		if rec.Code != http.StatusServiceUnavailable || codeOf(t, rec) != "browser_route_unavailable" {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		r.untouchedRoute()
	})
	t.Run("the worker is unreachable", func(t *testing.T) {
		r := newRouteEnv(t, true)
		n := r.node(r.owner.id, r.ws)
		r.rf.uidErr = fmt.Errorf("%w: down", browser.ErrUnreachable)
		if rec := r.enable(r.owner, n); rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		r.untouchedRoute()
	})
	t.Run("the stop fails after the commit", func(t *testing.T) {
		r := newRouteEnv(t, true)
		n := r.node(r.owner.id, r.ws)
		routedStart(t, r)
		r.rf.stopErr = errors.New("the worker went away")
		rec := r.enable(r.owner, n)
		if rec.Code != http.StatusServiceUnavailable || codeOf(t, rec) != "browser_route_unavailable" {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		if r.routeRows() != 0 || r.routeEvents() != 2 {
			t.Fatalf("the choice was not undone: rows %d events %d", r.routeRows(), r.routeEvents())
		}
		if r.log.count("revoke") == 0 {
			t.Fatal("the grant was not revoked")
		}
	})
}

func TestARoutedPersonNeverStartsDirect(t *testing.T) {
	cases := map[string]struct {
		arrange func(r *routeEnv, node int64)
		code    string
		status  int
	}{
		"the row cannot be read":   {func(r *routeEnv, _ int64) { r.rn.readErr = errors.New("database is locked") }, "internal", http.StatusInternalServerError},
		"the computer was removed": {func(r *routeEnv, n int64) { r.mustExec(`UPDATE nodes SET removed_at=1 WHERE id=?`, n) }, "browser_route_node_gone", http.StatusConflict},
		"another identity":         {func(r *routeEnv, n int64) { r.mustExec(`UPDATE nodes SET identity='another' WHERE id=?`, n) }, "browser_route_node_gone", http.StatusConflict},
		"no workspace left":        {func(r *routeEnv, n int64) { r.mustExec(`DELETE FROM node_workspaces WHERE node_id=?`, n) }, "browser_route_node_gone", http.StatusConflict},
		"the account is disabled": {func(r *routeEnv, _ int64) {
			r.mustExec(`UPDATE users SET disabled_at='2026-01-01T00:00:00Z' WHERE id=?`, r.owner.id)
		}, "browser_route_node_gone", http.StatusConflict},
		"the computer is offline":                         {func(r *routeEnv, _ int64) { r.rn.online = false }, "browser_route_node_offline", http.StatusServiceUnavailable},
		"the worker is unreachable":                       {func(r *routeEnv, _ int64) { r.rf.uidErr = fmt.Errorf("%w: down", browser.ErrUnreachable) }, string(apierr.CodeCLIWorkerNotReady), http.StatusServiceUnavailable},
		"the worker cannot route":                         {func(r *routeEnv, _ int64) { r.rf.uidErr = browser.ErrRouteUnavailable }, "browser_route_unavailable", http.StatusServiceUnavailable},
		"the computer doesn't report the home connection": {func(r *routeEnv, _ int64) { r.rn.home = false }, "browser_route_unavailable", http.StatusServiceUnavailable},
		"the grant is refused":                            {func(r *routeEnv, _ int64) { r.rn.grantErr = browser.ErrRouteNodeGone }, "browser_route_node_gone", http.StatusConflict},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRouteEnv(t, true)
			n := r.node(r.owner.id, r.ws)
			if rec := r.enable(r.owner, n); rec.Code != http.StatusOK {
				t.Fatalf("enable: %d %s", rec.Code, rec.Body)
			}
			c.arrange(r, n)
			before := len(r.log.all())
			if name != "the account is disabled" {
				rec := r.start(r.owner)
				if rec.Code != c.status || (c.code != "internal" && codeOf(t, rec) != c.code) {
					t.Fatalf("start: %d %s", rec.Code, rec.Body)
				}
			}
			_, err := r.tool(r.owner.id, "browser_open", `{"url":"https://example.com"}`)
			if err == nil {
				t.Fatal("a tool ran a browser for a person whose route cannot be used")
			}
			if c.code != "internal" && refusalCode(err) != apierr.Code(c.code) {
				t.Fatalf("the tool: %v", err)
			}
			for _, e := range r.log.all()[before:] {
				if strings.HasPrefix(e, "start-") || strings.HasPrefix(e, "do-") || strings.HasPrefix(e, "live") {
					t.Fatalf("the browser was called: %s", e)
				}
			}
			if s, ok := r.rf.running(r.owner.id); ok && s == nil {
				t.Fatal("a direct browser is running")
			}
		})
	}
}

func (r *routeEnv) mustExec(q string, args ...any) {
	r.t.Helper()
	if _, err := r.db.Exec(q, args...); err != nil {
		r.t.Fatal(err)
	}
}

func TestOfflineRefusesAStartButNotTheTabsOrTheLiveView(t *testing.T) {
	r := newRouteEnv(t, true)
	n := r.node(r.owner.id, r.ws)
	r.enable(r.owner, n)
	routedStart(t, r)
	r.rn.online = false
	if _, err := r.tool(r.owner.id, "browser_tabs", `{}`); err != nil {
		t.Fatalf("tabs with the computer offline: %v", err)
	}
	if _, err := r.svc.b.OpenLive(context.Background(), cliowner.Account{User: r.owner.id, Identity: fmt.Sprintf("%032x", r.owner.id)}); err != nil {
		t.Fatalf("the live view with the computer offline: %v", err)
	}
	if _, err := r.tool(r.owner.id, "browser_navigate", `{"tab":"T1","url":"https://example.com"}`); refusalCode(err) != "browser_route_node_offline" {
		t.Fatalf("an action that can start a browser: %v", err)
	}
}

func TestAComputerThatDoesNotReportTheHomeConnectionGetsNoGrantAndNoBrowser(t *testing.T) {
	r := newRouteEnv(t, true)
	n := r.node(r.owner.id, r.ws)
	r.enable(r.owner, n)
	r.rn.home = false
	grants, uids, before := r.log.count("grant"), r.rf.uidCalls, len(r.log.all())
	if rec := r.start(r.owner); rec.Code != http.StatusServiceUnavailable || codeOf(t, rec) != "browser_route_unavailable" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if _, err := r.tool(r.owner.id, "browser_open", `{"url":"https://example.com"}`); refusalCode(err) != "browser_route_unavailable" {
		t.Fatalf("a tool: %v", err)
	}
	if r.log.count("grant") != grants || r.rf.uidCalls != uids || len(r.log.all()) != before {
		t.Fatalf("a grant, the worker's uid or the browser was asked: %v", r.log.all()[before:])
	}
	r.rn.home = true
	routedStart(t, r)
	r.rn.home = false
	if _, err := r.tool(r.owner.id, "browser_tabs", `{}`); err != nil {
		t.Fatalf("tabs need no report: %v", err)
	}
}

func TestTheTestingBrowserIsNeverRouted(t *testing.T) {
	r := newRouteEnv(t, true)
	n := r.node(r.owner.id, r.ws)
	r.enable(r.owner, n)
	uids := r.rf.uidCalls
	if rec := r.owner.do(http.MethodPost, base+"/start", map[string]string{"browser": "testing"}); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if _, err := r.tool(r.owner.id, "browser_open", `{"browser":"testing","url":"https://example.com"}`); err != nil {
		t.Fatal(err)
	}
	for _, e := range r.log.all() {
		if strings.Contains(e, "testing") && strings.Contains(e, "routed=true") {
			t.Fatalf("the testing browser got a route: %s", e)
		}
	}
	if r.log.count("grant") != 0 || r.rf.uidCalls != uids {
		t.Fatal("a grant was issued for the testing browser")
	}
}

func TestRepeatedAndConcurrentStartsShareOneSecretAndOneBrowser(t *testing.T) {
	r := newRouteEnv(t, true)
	n := r.node(r.owner.id, r.ws)
	r.enable(r.owner, n)
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if rec := r.start(r.owner); rec.Code != http.StatusOK {
				t.Errorf("%d %s", rec.Code, rec.Body)
			}
		}()
	}
	wg.Wait()
	for range 3 {
		routedStart(t, r)
		if _, err := r.tool(r.owner.id, "browser_navigate", `{"tab":"T1","url":"https://example.com"}`); err != nil {
			t.Fatal(err)
		}
	}
	if r.rf.created != 1 {
		t.Fatalf("%d browsers were started for one person and one route", r.rf.created)
	}
	if got := r.log.count("grant renew=true"); got != 0 {
		t.Fatalf("a repeated start renewed the grant %d times", got)
	}
	seen := map[string]bool{}
	for _, s := range r.rf.secrets[r.owner.id] {
		seen[hex.EncodeToString(s)] = true
	}
	if len(seen) != 1 {
		t.Fatalf("%d different secrets reached the worker", len(seen))
	}
}

func TestTwoFirstStartsAtOnceShareOneSecretWhateverTheirTiming(t *testing.T) {
	r := newRouteEnv(t, true)
	n := r.node(r.owner.id, r.ws)
	r.enable(r.owner, n)
	r.rn.pauseFirst = true
	r.rn.second = make(chan struct{})
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if rec := r.start(r.owner); rec.Code != http.StatusOK {
				t.Errorf("%d %s", rec.Code, rec.Body)
			}
		}()
	}
	wg.Wait()
	if got := r.log.count("grant renew=true"); got != 0 || r.rf.created != 1 {
		t.Fatalf("the second start renewed the grant under the first (%d renewals, %d browsers)", got, r.rf.created)
	}
}

func TestAMissingEntryRenewsAndAnotherSecretReplacesTheBrowser(t *testing.T) {
	r := newRouteEnv(t, true)
	n := r.node(r.owner.id, r.ws)
	r.enable(r.owner, n)
	routedStart(t, r)
	p := r.svc.rt.person(r.owner.id)
	p.held = nil
	routedStart(t, r)
	if r.log.count("grant renew=true") != 1 {
		t.Fatalf("a grant with no secret kept was not renewed: %v", r.log.all())
	}
	if r.rf.created != 2 {
		t.Fatalf("the browser with the old secret was not replaced: %d", r.rf.created)
	}
	seen := map[string]bool{}
	for _, s := range r.rf.secrets[r.owner.id] {
		seen[hex.EncodeToString(s)] = true
	}
	if len(seen) != 2 {
		t.Fatalf("%d secrets", len(seen))
	}
}

func TestAMismatchedBrowserIsStoppedAndReplacedWhateverTheEntry(t *testing.T) {
	r := newRouteEnv(t, true)
	n := r.node(r.owner.id, r.ws)
	r.enable(r.owner, n)
	r.rf.sessions[r.owner.id] = nil
	if _, err := r.tool(r.owner.id, "browser_tabs", `{}`); err != nil {
		t.Fatalf("tabs: %v", err)
	}
	if _, ok := r.rf.running(r.owner.id); ok {
		t.Fatal("a direct browser survived a tabs call of a routed person")
	}
	r.rf.sessions[r.owner.id] = nil
	if _, err := r.svc.b.OpenLive(context.Background(), cliowner.Account{User: r.owner.id, Identity: fmt.Sprintf("%032x", r.owner.id)}); !errors.Is(err, browser.ErrNotRunning) {
		t.Fatalf("live: %v", err)
	}
	if _, ok := r.rf.running(r.owner.id); ok {
		t.Fatal("a direct browser survived a live view of a routed person")
	}
	r.rf.sessions[r.owner.id] = nil
	if _, err := r.tool(r.owner.id, "browser_open", `{"url":"https://example.com"}`); err != nil {
		t.Fatalf("open: %v", err)
	}
	if s, ok := r.rf.running(r.owner.id); !ok || s == nil {
		t.Fatal("the browser the tool started is direct")
	}
	r.putRoute(r.owner, `{"node_id":null}`)
	r.rf.sessions[r.owner.id] = &simRoute{fp: sha256.Sum256([]byte("old"))}
	if _, err := r.tool(r.owner.id, "browser_open", `{"url":"https://example.com"}`); err != nil {
		t.Fatalf("open after off: %v", err)
	}
	if s, ok := r.rf.running(r.owner.id); !ok || s != nil {
		t.Fatal("a routed browser survived turning the route off")
	}
}

func TestAChangeWaitsForAnAdmissionInFlightAndNoAdmissionSeesTheOldRowAfterIt(t *testing.T) {
	r := newRouteEnv(t, true)
	n := r.node(r.owner.id, r.ws)
	r.rf.hold = make(chan struct{})
	r.rf.entered = make(chan struct{}, 4)
	started := make(chan *httptest.ResponseRecorder, 1)
	go func() { started <- r.start(r.owner) }()
	select {
	case <-r.rf.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the start never reached the browser")
	}
	changed := make(chan *httptest.ResponseRecorder, 1)
	go func() { changed <- r.enable(r.owner, n) }()
	select {
	case <-changed:
		t.Fatal("the change did not wait for the admission in flight")
	case <-time.After(300 * time.Millisecond):
	}
	if r.routeRows() != 0 {
		t.Fatal("the row was written while an admission ran")
	}
	other := make(chan *httptest.ResponseRecorder, 1)
	go func() { other <- r.start(r.member) }()
	select {
	case <-r.rf.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("another person was blocked by the first person's change")
	}
	close(r.rf.hold)
	if rec := <-started; rec.Code != http.StatusOK {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	if rec := <-changed; rec.Code != http.StatusOK {
		t.Fatalf("change: %d %s", rec.Code, rec.Body)
	}
	if rec := <-other; rec.Code != http.StatusOK {
		t.Fatalf("the other person: %d %s", rec.Code, rec.Body)
	}
	if _, ok := r.rf.running(r.owner.id); ok {
		t.Fatal("the browser that started before the change was not stopped by it")
	}
	r.rf.hold = nil
	routedStart(t, r)
	if s, ok := r.rf.running(r.owner.id); !ok || s == nil {
		t.Fatal("a start after the change is direct")
	}
}

func TestTurningItOffWaitsForAnAdmissionInFlight(t *testing.T) {
	r := newRouteEnv(t, true)
	n := r.node(r.owner.id, r.ws)
	r.enable(r.owner, n)
	r.rf.hold = make(chan struct{})
	r.rf.entered = make(chan struct{}, 4)
	started := make(chan *httptest.ResponseRecorder, 1)
	go func() { started <- r.start(r.owner) }()
	select {
	case <-r.rf.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the start never reached the browser")
	}
	off := make(chan *httptest.ResponseRecorder, 1)
	go func() { off <- r.putRoute(r.owner, `{"node_id":null}`) }()
	select {
	case <-off:
		t.Fatal("turning the route off did not wait for the admission in flight")
	case <-time.After(300 * time.Millisecond):
	}
	if r.routeRows() != 1 {
		t.Fatal("the row was removed while an admission ran")
	}
	close(r.rf.hold)
	<-started
	if rec := <-off; rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestEnablingNeedsAUsableBrowserAndChangesNothingWithout(t *testing.T) {
	r := newRouteEnv(t, true)
	n := r.node(r.owner.id, r.ws)
	r.svc.usable = func(context.Context, int64) error { return cliaccounts.ErrNoBoundary }
	rec := r.enable(r.owner, n)
	if rec.Code != http.StatusConflict || codeOf(t, rec) != string(apierr.CodeBrowserSingleUser) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	r.untouchedRoute()
}

func TestAStopRevokesTheGrantAndOnlyForThePersonalBrowser(t *testing.T) {
	r := newRouteEnv(t, true)
	n := r.node(r.owner.id, r.ws)
	r.enable(r.owner, n)
	revokes := r.log.count("revoke")
	if rec := r.owner.do(http.MethodPost, base+"/stop", map[string]string{"browser": "testing"}); rec.Code != http.StatusNoContent {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if r.log.count("revoke") != revokes {
		t.Fatal("stopping the testing browser revoked the grant")
	}
	routedStart(t, r)
	if rec := r.owner.do(http.MethodPost, base+"/stop", map[string]string{"browser": "personal"}); rec.Code != http.StatusNoContent {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if r.log.count("revoke") != revokes+1 {
		t.Fatalf("stopping the personal browser did not revoke: %v", r.log.all())
	}
	if r.svc.rt.person(r.owner.id).held != nil {
		t.Fatal("the secret was kept after a stop")
	}
}

func TestTheStatusShowsTheRouteAndNothingSecret(t *testing.T) {
	r := newRouteEnv(t, true)
	n := r.node(r.owner.id, r.ws)
	r.enable(r.owner, n)
	routedStart(t, r)
	uids := r.rf.uidCalls
	grants := r.log.count("grant")
	rec := r.owner.do(http.MethodGet, base, nil)
	expect(t, rec, http.StatusOK)
	var raw struct {
		Route map[string]any `json:"route"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	for key := range raw.Route {
		switch key {
		case "node_id", "name", "state", "available":
		default:
			t.Errorf("the route status has a %q field", key)
		}
	}
	if r.rf.uidCalls != uids || r.log.count("grant") != grants {
		t.Fatal("reading the status asked the worker for an account or issued a grant")
	}
	for _, secret := range r.rf.secrets[r.owner.id] {
		for _, form := range []string{string(secret), hex.EncodeToString(secret), base64.StdEncoding.EncodeToString(secret)} {
			if strings.Contains(rec.Body.String(), form) {
				t.Fatal("the status holds the secret")
			}
		}
	}
	r.rn.online = false
	if st := decode[Status](t, r.owner.do(http.MethodGet, base, nil)); st.Route.State != browser.RouteOffline {
		t.Fatalf("offline: %+v", st.Route)
	}
	r.mustExec(`UPDATE nodes SET removed_at=1 WHERE id=?`, n)
	if st := decode[Status](t, r.owner.do(http.MethodGet, base, nil)); st.Route.State != browser.RouteGone || st.Route.NodeID != n {
		t.Fatalf("gone: %+v", st.Route)
	}
	r.rf.uidErr = browser.ErrRouteUnavailable
	if st := decode[Status](t, r.owner.do(http.MethodGet, base, nil)); st.Route.Available {
		t.Fatalf("available with a worker that cannot route: %+v", st.Route)
	}
}

type captureHandler struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (h *captureHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *captureHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.buf.WriteString(r.Message)
	r.Attrs(func(a slog.Attr) bool {
		fmt.Fprintf(&h.buf, " %s=%v", a.Key, a.Value)
		return true
	})
	h.buf.WriteByte('\n')
	return nil
}
func (h *captureHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *captureHandler) WithGroup(string) slog.Handler      { return h }

func TestTheSecretIsNeverLoggedRepliedOrAudited(t *testing.T) {
	h := &captureHandler{}
	old := slog.Default()
	slog.SetDefault(slog.New(h))
	t.Cleanup(func() { slog.SetDefault(old) })
	r := newRouteEnv(t, true)
	n := r.node(r.owner.id, r.ws)
	var replies strings.Builder
	rec := r.enable(r.owner, n)
	replies.WriteString(rec.Body.String())
	replies.WriteString(r.start(r.owner).Body.String())
	r.rf.stopErr = errors.New("down")
	_, err := r.tool(r.owner.id, "browser_open", `{"url":"https://example.com"}`)
	if err != nil {
		replies.WriteString(err.Error())
	}
	replies.WriteString(r.putRoute(r.owner, `{"node_id":null}`).Body.String())
	secrets := r.rf.secrets[r.owner.id]
	if len(secrets) == 0 {
		t.Fatal("no secret reached the worker")
	}
	audittest.NoSecrets(t, r.db, map[string]string{"the secret": hex.EncodeToString(secrets[0]), "its base64": base64.StdEncoding.EncodeToString(secrets[0])})
	h.mu.Lock()
	logged := h.buf.String()
	h.mu.Unlock()
	for _, secret := range secrets {
		for _, form := range []string{string(secret), hex.EncodeToString(secret), base64.StdEncoding.EncodeToString(secret)} {
			if strings.Contains(logged, form) || strings.Contains(replies.String(), form) {
				t.Fatal("the secret is in a log line or a reply")
			}
		}
	}
}

func TestASavedRouteIsKeptWhenTheRoutingBackendIsGone(t *testing.T) {
	r := newRouteEnvWith(t, func(svc *Service, _ *routeNodes, sqlDB *sql.DB) { svc.WithSavedRoutesGuard(sqlDB) })
	n := r.node(r.owner.id, r.ws)
	r.mustExec(`INSERT INTO browser_routes(user_id,node_id,set_at) VALUES(?,?,1)`, r.owner.id, n)
	rec := r.start(r.owner)
	if rec.Code != http.StatusServiceUnavailable || codeOf(t, rec) != "browser_route_unavailable" {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	if _, err := r.tool(r.owner.id, "browser_open", `{"url":"https://example.com"}`); refusalCode(err) != "browser_route_unavailable" {
		t.Fatalf("tool: %v", err)
	}
	if _, err := r.svc.b.OpenLive(context.Background(), cliowner.Account{User: r.owner.id, Identity: fmt.Sprintf("%032x", r.owner.id)}); !errors.Is(err, browser.ErrRouteUnavailable) {
		t.Fatalf("live: %v", err)
	}
	if rec := r.putRoute(r.owner, `{"node_id":null}`); rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("the setting is served without a routing backend: %d", rec.Code)
	}
	for _, e := range r.log.all() {
		if strings.HasPrefix(e, "start-") || strings.HasPrefix(e, "do-") || strings.HasPrefix(e, "live") {
			t.Fatalf("the browser was called for a person with a saved route: %s", e)
		}
	}
	if rec := r.start(r.member); rec.Code != http.StatusOK {
		t.Fatalf("a person with no route is refused: %d %s", rec.Code, rec.Body)
	}
	if s, ok := r.rf.running(r.member.id); !ok || s != nil {
		t.Fatal("the member's browser is not direct")
	}
	if st := decode[map[string]any](t, r.owner.do(http.MethodGet, base, nil)); st["route"] != nil {
		t.Fatalf("a route in the status: %v", st["route"])
	}
	before := len(r.log.all())
	r.mustExec(`ALTER TABLE browser_routes RENAME TO browser_routes_unreadable`)
	if rec := r.start(r.member); rec.Code == http.StatusOK {
		t.Fatal("a start was served while the saved routes could not be read")
	}
	if len(r.log.all()) != before {
		t.Fatal("the browser was called while the saved routes could not be read")
	}
}

func TestTheGuardGivesWayToTheRoutesWhenTheyAreWired(t *testing.T) {
	r := newRouteEnvWith(t, func(svc *Service, rn *routeNodes, sqlDB *sql.DB) {
		svc.WithSavedRoutesGuard(sqlDB)
		svc.WithRoutes(rn)
	})
	n := r.node(r.owner.id, r.ws)
	if rec := r.enable(r.owner, n); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	routedStart(t, r)
	if s, ok := r.rf.running(r.owner.id); !ok || s == nil {
		t.Fatal("the browser is not routed")
	}
}

func TestAFailedSwitchKeepsTheOldRouteAndTheNextStartIsStillRouted(t *testing.T) {
	r := newRouteEnv(t, true)
	a := r.node(r.owner.id, r.ws)
	b := r.node(r.owner.id, r.ws)
	if rec := r.enable(r.owner, a); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	routedStart(t, r)
	r.rf.stopErr = errors.New("the worker went away")
	rec := r.enable(r.owner, b)
	if rec.Code != http.StatusServiceUnavailable || codeOf(t, rec) != "browser_route_unavailable" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if r.count(`SELECT count(*) FROM browser_routes WHERE node_id=?`, a) != 1 || r.routeRows() != 1 {
		t.Fatal("the choice of the first computer was not kept by the failed switch")
	}
	r.rf.stopErr = nil
	routedStart(t, r)
	if s, ok := r.rf.running(r.owner.id); !ok || s == nil {
		t.Fatal("the start after a failed switch is direct")
	}
}

func TestASignedOutSessionCannotTurnTheRouteOff(t *testing.T) {
	r := newRouteEnv(t, true)
	n := r.node(r.owner.id, r.ws)
	if rec := r.enable(r.owner, n); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	events := r.routeEvents()
	entered, release := make(chan struct{}), make(chan struct{})
	inner := r.svc.account
	var once sync.Once
	r.svc.account = func(ctx context.Context, user int64) (cliowner.Account, error) {
		once.Do(func() {
			entered <- struct{}{}
			<-release
		})
		return inner(ctx, user)
	}
	off := make(chan *httptest.ResponseRecorder, 1)
	go func() { off <- r.putRoute(r.owner, `{"node_id":null}`) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the request never reached the account lookup")
	}
	if rec := r.owner.do(http.MethodPost, "/api/logout", nil); rec.Code != http.StatusNoContent && rec.Code != http.StatusOK {
		t.Fatalf("logout: %d %s", rec.Code, rec.Body)
	}
	close(release)
	rec := <-off
	if rec.Code != http.StatusUnauthorized || codeOf(t, rec) != "not_logged_in" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if r.routeRows() != 1 || r.routeEvents() != events {
		t.Fatalf("a signed-out session changed the route: rows %d, events %d of %d", r.routeRows(), r.routeEvents(), events)
	}
}

func TestAStopCannotRevokeTheGrantOfABrowserStartedWhileItWasAnswering(t *testing.T) {
	r := newRouteEnv(t, true)
	n := r.node(r.owner.id, r.ws)
	r.enable(r.owner, n)
	routedStart(t, r)
	r.rf.stopHold = make(chan struct{})
	r.rf.stopEntered = make(chan struct{}, 1)
	stopped := make(chan *httptest.ResponseRecorder, 1)
	go func() { stopped <- r.owner.do(http.MethodPost, base+"/stop", map[string]string{"browser": "personal"}) }()
	select {
	case <-r.rf.stopEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("the stop never reached the browser")
	}
	started := make(chan *httptest.ResponseRecorder, 1)
	go func() { started <- r.start(r.owner) }()
	select {
	case <-started:
		t.Fatal("a start was admitted while a stop was still answering")
	case <-time.After(300 * time.Millisecond):
	}
	close(r.rf.stopHold)
	if rec := <-stopped; rec.Code != http.StatusNoContent {
		t.Fatalf("stop: %d %s", rec.Code, rec.Body)
	}
	if rec := <-started; rec.Code != http.StatusOK {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	created := r.rf.created
	routedStart(t, r)
	if r.rf.created != created {
		t.Fatal("the browser started during the stop was replaced because the stop revoked its grant")
	}
}

func TestAFailedSwitchFromAComputerThatWentLetsTheNewChoiceStandAndAnswersHonestly(t *testing.T) {
	r := newRouteEnv(t, true)
	a := r.node(r.owner.id, r.ws)
	b := r.node(r.owner.id, r.ws)
	if rec := r.enable(r.owner, a); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	routedStart(t, r)
	r.mustExec(`UPDATE nodes SET removed_at=1 WHERE id=?`, a)
	if rec := r.start(r.owner); rec.Code != http.StatusConflict || codeOf(t, rec) != "browser_route_node_gone" {
		t.Fatalf("the computer that went was not refused: %d %s", rec.Code, rec.Body)
	}
	r.rf.stopErr = errors.New("the worker went away")
	rec := r.enable(r.owner, b)
	if rec.Code != http.StatusOK {
		t.Fatalf("the switch away from a computer that went was refused: %d %s", rec.Code, rec.Body)
	}
	if r.count(`SELECT count(*) FROM browser_routes WHERE node_id=?`, b) != 1 {
		t.Fatal("the new choice is not saved although the answer says it is")
	}
	r.rf.stopErr = nil
	routedStart(t, r)
	if s, ok := r.rf.running(r.owner.id); !ok || s == nil {
		t.Fatal("the start after the switch is direct")
	}
}

func TestACanceledStopThatWaitedBehindAnAdmissionLeavesTheNextStartRouted(t *testing.T) {
	r := newRouteEnv(t, true)
	n := r.node(r.owner.id, r.ws)
	r.enable(r.owner, n)
	routedStart(t, r)
	acct, err := r.svc.account(context.Background(), r.owner.id)
	if err != nil {
		t.Fatal(err)
	}
	r.rf.hold = make(chan struct{})
	r.rf.entered = make(chan struct{}, 4)
	started := make(chan *httptest.ResponseRecorder, 1)
	go func() { started <- r.start(r.owner) }()
	select {
	case <-r.rf.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the start never reached the browser")
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.rf.stopErr = context.Canceled
	stopped := make(chan error, 1)
	go func() { stopped <- r.svc.rt.Stop(ctx, acct, browser.Personal) }()
	time.Sleep(100 * time.Millisecond)
	cancel()
	close(r.rf.hold)
	if rec := <-started; rec.Code != http.StatusOK {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	select {
	case err := <-stopped:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("the canceled stop answered %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the canceled stop never ended")
	}
	r.rf.hold, r.rf.stopErr = nil, nil
	routedStart(t, r)
	if s, ok := r.rf.running(r.owner.id); !ok || s == nil {
		t.Fatal("the browser after a canceled stop is not routed")
	}
	if rec := r.owner.do(http.MethodPost, base+"/stop", map[string]string{"browser": "personal"}); rec.Code != http.StatusNoContent {
		t.Fatalf("a later stop: %d %s", rec.Code, rec.Body)
	}
}

func TestASwitchThatSavedTheChoiceSaysSoEvenWhenTheBrowserStatusCannotBeRead(t *testing.T) {
	r := newRouteEnv(t, true)
	a := r.node(r.owner.id, r.ws)
	b := r.node(r.owner.id, r.ws)
	if rec := r.enable(r.owner, a); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	routedStart(t, r)
	r.mustExec(`UPDATE nodes SET removed_at=1 WHERE id=?`, a)
	r.rf.stopErr = errors.New("the worker went away")
	r.rf.mu.Lock()
	r.rf.down = true
	r.rf.mu.Unlock()
	rec := r.enable(r.owner, b)
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	route, _ := decode[map[string]any](t, rec)["route"].(map[string]any)
	if route == nil || route["node_id"] != float64(b) {
		t.Fatalf("the reply does not carry the saved route: %s", rec.Body)
	}
	if r.count(`SELECT count(*) FROM browser_routes WHERE node_id=?`, b) != 1 {
		t.Fatal("the new choice is not saved")
	}
}

func TestEnablingNeedsABridgeAndAComputerThatCanServeItAndChangesNothingOtherwise(t *testing.T) {
	for name, arrange := range map[string]func(*routeEnv){
		"no bridge is serving": func(r *routeEnv) { r.rn.bridge = false },
		"the computer is online and doesn't report the home connection": func(r *routeEnv) { r.rn.home = false },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRouteEnv(t, true)
			n := r.node(r.owner.id, r.ws)
			routedStart(t, r)
			arrange(r)
			if rec := r.enable(r.owner, n); rec.Code != http.StatusServiceUnavailable || codeOf(t, rec) != "browser_route_unavailable" {
				t.Fatalf("%d %s", rec.Code, rec.Body)
			}
			r.untouchedRoute()
			if _, running := r.rf.running(r.owner.id); !running {
				t.Fatal("the direct browser was stopped for a choice that wasn't made")
			}
		})
	}
	r := newRouteEnv(t, true)
	n := r.node(r.owner.id, r.ws)
	r.rn.online, r.rn.home = false, false
	if rec := r.enable(r.owner, n); rec.Code != http.StatusOK {
		t.Fatalf("a computer that is offline can be chosen: %d %s", rec.Code, rec.Body)
	}
	if rec := r.start(r.owner); codeOf(t, rec) != "browser_route_node_offline" {
		t.Fatalf("and then the start says it is offline: %d %s", rec.Code, rec.Body)
	}
	r.rn.online = true
	if rec := r.start(r.owner); codeOf(t, rec) != "browser_route_unavailable" {
		t.Fatalf("online without the report: %d %s", rec.Code, rec.Body)
	}
	r.rn.home = true
	routedStart(t, r)
}

func TestWithoutABridgeNoRoutedBrowserStartsButAttachingToARunningOneStillWorks(t *testing.T) {
	r := newRouteEnv(t, true)
	n := r.node(r.owner.id, r.ws)
	r.enable(r.owner, n)
	routedStart(t, r)
	r.rn.bridge = false
	grants, before := r.log.count("grant"), len(r.log.all())
	if rec := r.start(r.owner); codeOf(t, rec) != "browser_route_unavailable" {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	if _, err := r.tool(r.owner.id, "browser_navigate", `{"tab":"T1","url":"https://example.com"}`); refusalCode(err) != "browser_route_unavailable" {
		t.Fatalf("an action that can start a browser: %v", err)
	}
	if r.log.count("grant") != grants || len(r.log.all()) != before {
		t.Fatalf("a grant or the browser was asked: %v", r.log.all()[before:])
	}
	if _, err := r.tool(r.owner.id, "browser_tabs", `{}`); err != nil {
		t.Fatalf("tabs: %v", err)
	}
	if _, err := r.svc.b.OpenLive(context.Background(), cliowner.Account{User: r.owner.id, Identity: fmt.Sprintf("%032x", r.owner.id)}); err != nil {
		t.Fatalf("the live view: %v", err)
	}
	r.rn.bridge = true
	routedStart(t, r)
}

func TestTheStatusSaysWhetherTheChosenRouteCanBeUsed(t *testing.T) {
	r := newRouteEnv(t, true)
	n := r.node(r.owner.id, r.ws)
	get := func() Status { return decode[Status](t, r.owner.do(http.MethodGet, base, nil)) }
	if st := get(); st.Route == nil || !st.Route.Available || st.Route.State != browser.RouteDirect {
		t.Fatalf("direct: %+v", st.Route)
	}
	r.rn.bridge = false
	if st := get(); st.Route == nil || st.Route.Available {
		t.Fatalf("no bridge: %+v", st.Route)
	}
	r.rn.bridge = true
	r.enable(r.owner, n)
	if st := get(); st.Route == nil || !st.Route.Available || st.Route.State != browser.RouteRouted {
		t.Fatalf("routed: %+v", st.Route)
	}
	r.rn.home = false
	if st := get(); st.Route == nil || st.Route.Available || st.Route.State != browser.RouteRouted {
		t.Fatalf("online and not reporting: %+v", st.Route)
	}
	r.rn.online = false
	if st := get(); st.Route == nil || st.Route.State != browser.RouteOffline {
		t.Fatalf("offline: %+v", st.Route)
	}
	r.rn.online, r.rn.home = true, true
	rec := r.start(r.owner)
	if st := decode[Status](t, rec); rec.Code != http.StatusOK || st.Route == nil || st.Route.State != browser.RouteRouted || st.Route.NodeID != n {
		t.Fatalf("the start's own answer: %d %s", rec.Code, rec.Body)
	}
}

func TestAComputerThatLosesTheHomeConnectionWhileEnablingIsRefusedAndNothingChanges(t *testing.T) {
	r := newRouteEnv(t, true)
	n := r.node(r.owner.id, r.ws)
	routedStart(t, r)
	r.rf.onUID = func() {
		r.rn.mu.Lock()
		r.rn.home = false
		r.rn.mu.Unlock()
	}
	if rec := r.enable(r.owner, n); rec.Code != http.StatusServiceUnavailable || codeOf(t, rec) != "browser_route_unavailable" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if r.routeRows() != 0 || r.routeEvents() != 0 {
		t.Fatal("a choice was saved for a computer that stopped reporting the home connection")
	}
	if _, running := r.rf.running(r.owner.id); !running {
		t.Fatal("the direct browser was stopped for a choice that wasn't made")
	}
}

func TestADirectStartStaysSuccessfulWhenReadingTheRouteForItsReplyFails(t *testing.T) {
	r := newRouteEnv(t, true)
	r.rf.afterStart = func() {
		r.rn.mu.Lock()
		r.rn.readErr = errors.New("a transient read error")
		r.rn.mu.Unlock()
	}
	rec := r.start(r.owner)
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if _, running := r.rf.running(r.owner.id); !running {
		t.Fatal("the browser did not start")
	}
	if route, _ := decode[map[string]any](t, rec)["route"].(map[string]any); route == nil || route["state"] != "direct" {
		t.Fatalf("the reply does not say the browser is direct: %s", rec.Body)
	}
}

func TestARoutedStartStillCarriesItsRouteWhenReadingTheRouteForItsReplyFails(t *testing.T) {
	r := newRouteEnv(t, true)
	n := r.node(r.owner.id, r.ws)
	r.enable(r.owner, n)
	r.rf.afterStart = func() {
		r.rn.mu.Lock()
		r.rn.readErr = errors.New("a transient read error")
		r.rn.mu.Unlock()
	}
	rec := r.start(r.owner)
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if sess, running := r.rf.running(r.owner.id); !running || sess == nil {
		t.Fatal("no routed browser is running")
	}
	route, _ := decode[map[string]any](t, rec)["route"].(map[string]any)
	if route == nil || route["state"] != "routed" || route["node_id"] != float64(n) {
		t.Fatalf("the reply lost the route the browser was started with: %s", rec.Body)
	}
}
