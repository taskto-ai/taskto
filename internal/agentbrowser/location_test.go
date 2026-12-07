package agentbrowser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/drain"
	"taskto.ai/taskto/internal/nodes"
	"taskto.ai/taskto/internal/serverkey"
)

type locEnv struct {
	*env
	nodes         *nodes.Service
	key           *serverkey.Key
	owner, member *client
}

func newLocEnv(t *testing.T) *locEnv {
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
	fake := newFake()
	ns := nodes.New(sqlDB, key)
	e := &env{t: t, db: sqlDB, b: fake, svc: New(fake, nil, testAccount).WithLocations(ns)}
	mux := http.NewServeMux()
	a := auth.New(sqlDB, auth.Options{HashParams: auth.Params{Memory: 64, Time: 1, Threads: 1}, SetupToken: setupToken, InsecureCookies: true, Key: key})
	a.Routes(mux)
	e.svc.Routes(mux, a)
	e.h = mux
	l := &locEnv{env: e, nodes: ns, key: key}
	l.owner, l.member = e.setup()
	return l
}

func (l *locEnv) node(user int64, workspaces ...int64) int64 {
	l.t.Helper()
	res, err := l.db.Exec(`INSERT INTO nodes(user_id,identity,credential_hash,name,os,version,address,phrase,expires_at,confirmed_at) SELECT id,cli_identity,randomblob(32),'laptop','linux','1','','amber',0,1 FROM users WHERE id=?`, user)
	if err != nil {
		l.t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	for _, ws := range workspaces {
		if _, err := l.db.Exec(`INSERT INTO node_workspaces(node_id,workspace_id,user_id) VALUES(?,?,?)`, id, ws, user); err != nil {
			l.t.Fatal(err)
		}
	}
	return id
}

func (l *locEnv) count(q string, args ...any) int {
	l.t.Helper()
	var n int
	if err := l.db.QueryRow(q, args...).Scan(&n); err != nil {
		l.t.Fatal(err)
	}
	return n
}

func (l *locEnv) untouched() {
	l.t.Helper()
	if l.count(`SELECT count(*) FROM browser_locations`) != 0 || l.count(`SELECT count(*) FROM audit_events WHERE action='browser_location_changed'`) != 0 {
		l.t.Fatal("a refused request left a choice or an audit event")
	}
}

func (l *locEnv) serverTouched() bool {
	l.b.mu.Lock()
	defer l.b.mu.Unlock()
	return len(l.b.actions) != 0 || l.anyRunning() || len(l.b.lives) != 0
}

func (l *locEnv) anyRunning() bool {
	for _, kinds := range l.b.running {
		for _, on := range kinds {
			if on {
				return true
			}
		}
	}
	return false
}

const locationPath = base + "/location"

func choosing(node int64, extra string) string {
	return fmt.Sprintf(`{"node_id":%d,%s}`, node, extra)
}

func pw(p string) string { return fmt.Sprintf(`"password":%q`, p) }

func (l *locEnv) put(c *client, body string, header ...string) *httptest.ResponseRecorder {
	l.t.Helper()
	r := httptest.NewRequest(http.MethodPut, locationPath, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	if c.cookie != nil {
		r.AddCookie(c.cookie)
	}
	rec := httptest.NewRecorder()
	l.h.ServeHTTP(rec, r)
	return rec
}

func refusalCode(err error) apierr.Code {
	var r *agenttools.Refusal
	if errors.As(err, &r) {
		return r.Code
	}
	return ""
}

func codeOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	return decode[map[string]any](t, rec)["code"].(string)
}

func TestLocationBodyRules(t *testing.T) {
	l := newLocEnv(t)
	n := l.node(l.owner.id, l.ws)
	id := fmt.Sprint(n)
	pass := pw(password)
	l.choose(n)
	for name, body := range map[string]string{
		"nothing":                     ``,
		"an array":                    `[]`,
		"an empty object":             `{}`,
		"no node_id":                  `{` + pass + `}`,
		"a duplicate node_id":         `{"node_id":null,"node_id":null}`,
		"a duplicate password":        `{"node_id":` + id + `,` + pass + `,` + pass + `}`,
		"null with a password":        `{"node_id":null,` + pass + `}`,
		"null with a code":            `{"node_id":null,"code":"123456"}`,
		"an unknown field":            `{"node_id":null,"allow_lan":true}`,
		"a different case":            `{"Node_ID":null}`,
		"a password in another case":  `{"node_id":` + id + `,"Password":"` + password + `"}`,
		"a duplicate code":            `{"node_id":` + id + `,` + pass + `,"code":"1","code":"2"}`,
		"a duplicate number":          `{"node_id":` + id + `,"node_id":` + id + `,` + pass + `}`,
		"a fraction":                  `{"node_id":1.5,` + pass + `}`,
		"an exponent":                 `{"node_id":1e0,` + pass + `}`,
		"a string":                    `{"node_id":"` + id + `",` + pass + `}`,
		"zero":                        `{"node_id":0,` + pass + `}`,
		"negative":                    `{"node_id":-1,` + pass + `}`,
		"a boolean":                   `{"node_id":true}`,
		"trailing data":               `{"node_id":null}{}`,
		"trailing text":               `{"node_id":null} x`,
		"a password that is a number": `{"node_id":` + id + `,"password":1}`,
		"over 16 KiB":                 `{"node_id":` + id + `,"password":"` + strings.Repeat("a", 17<<10) + `"}`,
	} {
		rec := l.put(l.owner, body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if l.count(`SELECT count(*) FROM browser_locations WHERE node_id=?`, n) != 1 || l.count(`SELECT count(*) FROM audit_events WHERE action='browser_location_changed'`) != 1 {
		t.Fatal("a refused body changed the choice or recorded an event")
	}
	if rec := l.put(l.owner, `{"node_id":null}`); rec.Code != http.StatusOK {
		t.Fatalf("the plain body: %d %s", rec.Code, rec.Body)
	}
}

func (l *locEnv) twoFactor() {
	l.t.Helper()
	sealed, err := l.key.Seal([]byte("12345678901234567890"), []byte(fmt.Sprintf("taskto auth totp v1 user %d", l.owner.id)))
	if err != nil {
		l.t.Fatal(err)
	}
	if _, err := l.db.Exec(`INSERT INTO user_totp(user_id,secret,enabled_at) VALUES(?,?,'2026-01-01T00:00:00Z')`, l.owner.id, sealed); err != nil {
		l.t.Fatal(err)
	}
}

func TestLocationChangeNeedsAPasswordForAComputer(t *testing.T) {
	l := newLocEnv(t)
	n := l.node(l.owner.id, l.ws)
	for name, c := range map[string]struct {
		body   string
		status int
		code   string
	}{
		"no password":       {`{"node_id":` + fmt.Sprint(n) + `}`, 400, "current_password_required"},
		"an empty password": {choosing(n, pw("")), 400, "current_password_required"},
		"a wrong password":  {choosing(n, pw("fake-wrong-password")), 403, "wrong_password"},
	} {
		rec := l.put(l.owner, c.body)
		if rec.Code != c.status || codeOf(t, rec) != c.code {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	l.untouched()
	rec := l.put(l.owner, choosing(n, pw(password)))
	if rec.Code != http.StatusOK {
		t.Fatalf("the right password: %d %s", rec.Code, rec.Body)
	}
	st := decode[Status](t, rec)
	if st.Location == nil || st.Location.Kind != browser.OnComputer || st.Location.NodeID != n || st.Location.Name != "laptop" || st.Location.Online || st.Enabled || st.ReasonCode != apierr.CodeBrowserOnComputer {
		t.Fatalf("status %+v", st)
	}
	back := l.put(l.owner, `{"node_id":null}`)
	if back.Code != http.StatusOK || decode[Status](t, back).Location.Kind != browser.OnServer {
		t.Fatalf("back to the server asks nothing: %d %s", back.Code, back.Body)
	}
}

func TestLocationChangeNeedsTheSecondStepToo(t *testing.T) {
	l := newLocEnv(t)
	n := l.node(l.owner.id, l.ws)
	l.twoFactor()
	for name, body := range map[string]string{"no code": choosing(n, pw(password)), "a wrong code": choosing(n, pw(password)+`,"code":"000000"`)} {
		rec := l.put(l.owner, body)
		if rec.Code != http.StatusForbidden || codeOf(t, rec) != "wrong_two_factor_code" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	l.untouched()
	if rec := l.put(l.owner, `{"node_id":null}`); rec.Code != http.StatusOK {
		t.Fatalf("back to the server: %d %s", rec.Code, rec.Body)
	}
}

func TestAccessTokenCannotChangeTheLocation(t *testing.T) {
	l := newLocEnv(t)
	n := l.node(l.owner.id, l.ws)
	for name, body := range map[string]string{"to a computer": choosing(n, pw(password)), "to the server": `{"node_id":null}`} {
		rec := l.put(l.owner, body, "Authorization", "Bearer "+auth.AccessTokenPrefix+"x")
		if rec.Code != http.StatusForbidden || codeOf(t, rec) != "token_refused" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	l.untouched()
}

func TestLocationChangeNeedsTheSameOrigin(t *testing.T) {
	l := newLocEnv(t)
	n := l.node(l.owner.id, l.ws)
	for name, body := range map[string]string{"to a computer": choosing(n, pw(password)), "to the server": `{"node_id":null}`} {
		rec := l.put(l.owner, body, "Sec-Fetch-Site", "cross-site")
		if rec.Code != http.StatusForbidden || codeOf(t, rec) != "cross_origin" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
		rec = l.put(l.owner, body, "Content-Type", "text/plain")
		if rec.Code != http.StatusUnsupportedMediaType {
			t.Errorf("%s as text: %d %s", name, rec.Code, rec.Body)
		}
	}
	l.untouched()
}

func TestAnotherUserCannotChooseMyComputer(t *testing.T) {
	l := newLocEnv(t)
	mine := l.node(l.owner.id, l.ws)
	var missing int64 = 9999
	var first string
	for _, node := range []int64{mine, missing} {
		rec := l.put(l.member, choosing(node, pw(password)))
		if rec.Code != http.StatusNotFound || codeOf(t, rec) != "node_not_found" {
			t.Fatalf("node %d: %d %s", node, rec.Code, rec.Body)
		}
		if first == "" {
			first = rec.Body.String()
		} else if rec.Body.String() != first {
			t.Fatalf("another's node and a missing node answer differently: %s / %s", first, rec.Body)
		}
	}
	rec := l.put(l.member, choosing(mine, pw("fake-wrong-password")))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("a wrong password for another's node: %d", rec.Code)
	}
	l.untouched()
	if st := decode[Status](t, l.member.do(http.MethodGet, base, nil)); st.Location.Kind != browser.OnServer || !st.Enabled {
		t.Fatalf("the member's status %+v", st)
	}
	if _, err := l.svc.Call(context.Background(), 1, l.member.id, 1, "browser_open", json.RawMessage(`{"url":"https://example.com"}`)); err != nil {
		t.Fatalf("the member's tool: %v", err)
	}
	if st := decode[Status](t, l.owner.do(http.MethodGet, base, nil)); st.Location.Kind != browser.OnServer {
		t.Fatalf("the owner's status %+v", st)
	}
}

func (l *locEnv) choose(node int64) {
	l.t.Helper()
	if rec := l.put(l.owner, choosing(node, pw(password))); rec.Code != http.StatusOK {
		l.t.Fatalf("choosing: %d %s", rec.Code, rec.Body)
	}
}

func TestAComputerChoiceNeverFallsBackToTheServer(t *testing.T) {
	l := newLocEnv(t)
	n := l.node(l.owner.id, l.ws)
	l.choose(n)
	if st := decode[Status](t, l.owner.do(http.MethodGet, base, nil)); st.Enabled || len(st.Browsers) != 0 || st.ReasonCode != apierr.CodeBrowserOnComputer {
		t.Fatalf("status %+v", st)
	}
	for _, path := range []string{"/start", "/stop"} {
		rec := l.owner.do(http.MethodPost, base+path, map[string]string{"browser": "personal"})
		if rec.Code != http.StatusConflict || codeOf(t, rec) != "browser_on_computer" {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	rec := l.owner.do(http.MethodGet, base+"/live", nil)
	if rec.Code != http.StatusConflict || codeOf(t, rec) != "browser_on_computer" {
		t.Errorf("live: %d %s", rec.Code, rec.Body)
	}
	for tool, args := range map[string]string{"browser_tabs": `{}`, "browser_open": `{"url":"https://example.com"}`, "browser_snapshot": `{"tab":"T1"}`, "browser_help": `{"tab":"T1","reason":"login","message":"sign in"}`} {
		_, err := l.svc.Call(context.Background(), 1, l.owner.id, 1, tool, json.RawMessage(args))
		if refusalCode(err) != apierr.CodeBrowserOnComputer {
			t.Errorf("%s: %v", tool, err)
		}
	}
	if l.serverTouched() {
		t.Fatal("the server's browser was reached")
	}
}

func TestLocationIsReadOnEveryCall(t *testing.T) {
	l := newLocEnv(t)
	n := l.node(l.owner.id, l.ws)
	call := func() error {
		_, err := l.svc.Call(context.Background(), 1, l.owner.id, 1, "browser_tabs", json.RawMessage(`{}`))
		return err
	}
	if err := call(); err != nil {
		t.Fatal(err)
	}
	l.choose(n)
	if err := call(); err == nil {
		t.Fatal("a call after the choice reached the server's browser")
	}
	if rec := l.put(l.owner, `{"node_id":null}`); rec.Code != http.StatusOK {
		t.Fatal(rec.Body)
	}
	if err := call(); err != nil {
		t.Fatalf("a call after moving back: %v", err)
	}
	if _, err := l.db.Exec(`INSERT INTO browser_locations(user_id,node_id,set_at) VALUES(?,?,1)`, l.owner.id, n); err != nil {
		t.Fatal(err)
	}
	if err := call(); err == nil {
		t.Fatal("a choice written behind the service's back was not seen")
	}
}

func TestStatusWithAGoneNodeStillShowsTheChoice(t *testing.T) {
	l := newLocEnv(t)
	n := l.node(l.owner.id, l.ws)
	l.choose(n)
	if err := l.nodes.Revoke(context.Background(), l.owner.id, n); err != nil {
		t.Fatal(err)
	}
	st := decode[Status](t, l.owner.do(http.MethodGet, base, nil))
	if st.Enabled || st.ReasonCode != apierr.CodeBrowserNodeGone || st.Location == nil || st.Location.Kind != browser.OnComputer || !st.Location.Gone || st.Location.Online {
		t.Fatalf("status %+v", st)
	}
	if _, err := l.svc.Call(context.Background(), 1, l.owner.id, 1, "browser_tabs", json.RawMessage(`{}`)); refusalCode(err) != apierr.CodeBrowserNodeGone {
		t.Fatalf("a tool: %v", err)
	}
	rec := l.owner.do(http.MethodPost, base+"/start", map[string]string{})
	if rec.Code != http.StatusConflict || codeOf(t, rec) != "browser_node_gone" {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	if l.serverTouched() {
		t.Fatal("the server's browser was reached")
	}
	if rec := l.put(l.owner, choosing(n, pw(password))); rec.Code != http.StatusNotFound {
		t.Fatalf("choosing the removed computer again: %d", rec.Code)
	}
}

func TestSwitchingBackNeverContactsTheNode(t *testing.T) {
	l := newLocEnv(t)
	n := l.node(l.owner.id, l.ws)
	l.choose(n)
	if err := l.nodes.Revoke(context.Background(), l.owner.id, n); err != nil {
		t.Fatal(err)
	}
	rec := l.put(l.owner, `{"node_id":null}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if st := decode[Status](t, rec); !st.Enabled || st.Location.Kind != browser.OnServer {
		t.Fatalf("status %+v", st)
	}
	var target int64
	var details string
	if err := l.db.QueryRow(`SELECT target_id,details FROM audit_events WHERE action='browser_location_changed' ORDER BY id DESC LIMIT 1`).Scan(&target, &details); err != nil || target != n || details != `{"on_computer":false}` {
		t.Fatalf("the event: %d %s %v", target, details, err)
	}
}

func TestLocationChangeIsAudited(t *testing.T) {
	l := newLocEnv(t)
	n := l.node(l.owner.id, l.ws)
	l.choose(n)
	again := l.put(l.owner, choosing(n, pw("fake-wrong-password")))
	if again.Code != http.StatusOK {
		t.Fatalf("the computer already chosen asks nothing: %d %s", again.Code, again.Body)
	}
	if got := l.count(`SELECT count(*) FROM audit_events WHERE action='browser_location_changed' AND actor_id=? AND target_type='node' AND target_id=? AND details='{"on_computer":true}'`, l.owner.id, n); got != 1 {
		t.Fatalf("%d events for the choice", got)
	}
	if rec := l.put(l.owner, `{"node_id":null}`); rec.Code != http.StatusOK {
		t.Fatal(rec.Body)
	}
	if rec := l.put(l.owner, `{"node_id":null}`); rec.Code != http.StatusOK {
		t.Fatal(rec.Body)
	}
	if got := l.count(`SELECT count(*) FROM audit_events WHERE action='browser_location_changed'`); got != 2 {
		t.Fatalf("%d events", got)
	}
	audittest.NoSecrets(t, l.db, map[string]string{"the password": password})
}

func TestRefusedLocationChangeRecordsNothing(t *testing.T) {
	l := newLocEnv(t)
	n := l.node(l.owner.id, l.ws)
	bare := l.node(l.owner.id)
	l.put(l.owner, choosing(n, pw("fake-wrong-password")))
	l.put(l.owner, choosing(bare, pw(password)))
	l.put(l.owner, choosing(9999, pw(password)))
	l.put(l.owner, `{"node_id":`+fmt.Sprint(n)+`,"x":1}`)
	l.put(l.member, choosing(n, pw(password)))
	l.untouched()
}

func TestAuditFailureRollsTheChoiceBack(t *testing.T) {
	l := newLocEnv(t)
	n := l.node(l.owner.id, l.ws)
	if _, err := l.db.Exec(`CREATE TRIGGER refuse_location_audit BEFORE INSERT ON audit_events WHEN NEW.action='browser_location_changed' BEGIN SELECT RAISE(ABORT,'no audit'); END`); err != nil {
		t.Fatal(err)
	}
	if rec := l.put(l.owner, choosing(n, pw(password))); rec.Code != http.StatusInternalServerError {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if l.count(`SELECT count(*) FROM browser_locations`) != 0 {
		t.Fatal("the choice stood without its audit row")
	}
}

func TestStatusAndRoutesWithoutLocations(t *testing.T) {
	e := newEnv(t, newFake(), nil)
	owner, _ := e.setup()
	st := decode[Status](t, owner.do(http.MethodGet, base, nil))
	if st.Location != nil || !st.Enabled {
		t.Fatalf("status %+v", st)
	}
	rec := owner.do(http.MethodPut, locationPath, map[string]any{"node_id": nil})
	if rec.Code == http.StatusOK {
		t.Fatalf("the route is mounted without a service behind it: %d", rec.Code)
	}
}

func TestLiveViewEndsWhenTheChoiceMovesToAComputer(t *testing.T) {
	old := liveRecheck
	t.Cleanup(func() { liveRecheck = old })
	liveRecheck = 20 * time.Millisecond
	l := newLocEnv(t)
	n := l.node(l.owner.id, l.ws)
	srv := liveServer(t, l.h)
	ws := openLive(t, srv, l.owner)
	other := openLive(t, srv, l.member)
	l.choose(n)
	if !liveEnds(ws) {
		t.Fatal("the live view outlived the move to a computer")
	}
	if _, err := other.Write([]byte("ping\n")); err != nil {
		t.Fatal(err)
	}
	if got := readLine(t, other); got != "ping" {
		t.Fatalf("another person's live view: %q", got)
	}
}

type holdingLocations struct {
	Locations
	armed   atomic.Bool
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (h *holdingLocations) BrowserLocation(ctx context.Context, user int64) (browser.Location, error) {
	if h.armed.Load() {
		h.once.Do(func() { close(h.entered) })
		<-h.release
	}
	return h.Locations.BrowserLocation(ctx, user)
}

func TestLiveViewHandlerWaitsForItsLocationCheck(t *testing.T) {
	old := liveRecheck
	t.Cleanup(func() { liveRecheck = old })
	liveRecheck = 20 * time.Millisecond
	l := newLocEnv(t)
	hold := &holdingLocations{Locations: l.nodes, entered: make(chan struct{}), release: make(chan struct{})}
	l.svc.WithLocations(hold)
	tracker := drain.New()
	srv := httptest.NewServer(tracker.Handler(l.h))
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(hold.release) }) }
	t.Cleanup(func() {
		release()
		if err := tracker.Shutdown(srv.Config, 0, 5*time.Second); err != nil {
			t.Errorf("a live view outlived the test: %v", err)
		}
	})
	ws := openLive(t, srv, l.owner)
	hold.armed.Store(true)
	select {
	case <-hold.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the live view never checked where the browser runs")
	}
	if err := ws.Close(); err != nil {
		t.Fatal(err)
	}
	tracker.Stop()
	if err := tracker.Wait(100 * time.Millisecond); !errors.Is(err, drain.ErrBusy) {
		t.Fatalf("the live view's handler returned while its check of the location was still running: %v", err)
	}
	release()
	if err := tracker.Wait(5 * time.Second); err != nil {
		t.Fatalf("the live view's handler never returned after its check ended: %v", err)
	}
}

func TestMoveToTheServerIsAcknowledgedWhenTheServerBrowserFails(t *testing.T) {
	l := newLocEnv(t)
	n := l.node(l.owner.id, l.ws)
	l.choose(n)
	if err := l.nodes.Revoke(context.Background(), l.owner.id, n); err != nil {
		t.Fatal(err)
	}
	l.b.mu.Lock()
	l.b.down = true
	l.b.mu.Unlock()
	rec := l.put(l.owner, `{"node_id":null}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if st := decode[Status](t, rec); st.Location == nil || st.Location.Kind != browser.OnServer || st.Enabled {
		t.Fatalf("status %+v", st)
	}
	if l.count(`SELECT count(*) FROM browser_locations`) != 0 || l.count(`SELECT count(*) FROM audit_events WHERE action='browser_location_changed' AND target_id=? AND details='{"on_computer":false}'`, n) != 1 {
		t.Fatal("the move was not committed with its event")
	}
}

func TestAnUnusableChoiceIsNeverTheServer(t *testing.T) {
	for name, c := range map[string]struct {
		change string
		code   apierr.Code
	}{
		"another identity":   {`UPDATE nodes SET identity='another'`, apierr.CodeBrowserNodeGone},
		"the last workspace": {`DELETE FROM node_workspaces`, apierr.CodeBrowserOnComputer},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLocEnv(t)
			n := l.node(l.owner.id, l.ws)
			l.choose(n)
			if _, err := l.db.Exec(c.change); err != nil {
				t.Fatal(err)
			}
			if st := decode[Status](t, l.owner.do(http.MethodGet, base, nil)); st.Enabled || st.ReasonCode != c.code || st.Location == nil || st.Location.Kind != browser.OnComputer {
				t.Fatalf("status %+v", st)
			}
			for _, path := range []string{"/start", "/stop"} {
				if rec := l.owner.do(http.MethodPost, base+path, map[string]string{}); rec.Code != http.StatusConflict || codeOf(t, rec) != string(c.code) {
					t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
				}
			}
			if _, err := l.svc.Call(context.Background(), 1, l.owner.id, 1, "browser_tabs", json.RawMessage(`{}`)); refusalCode(err) != c.code {
				t.Errorf("a tool: %v", err)
			}
			if l.serverTouched() {
				t.Fatal("the server's browser was reached")
			}
		})
	}
}

type failingLocations struct{ Locations }

func (failingLocations) BrowserLocation(context.Context, int64) (browser.Location, error) {
	return browser.Location{}, errors.New("the database is gone")
}

func TestAFailedLocationReadIsNeverTheServer(t *testing.T) {
	l := newLocEnv(t)
	l.svc.WithLocations(failingLocations{l.nodes})
	if rec := l.owner.do(http.MethodGet, base, nil); rec.Code != http.StatusInternalServerError {
		t.Errorf("status: %d %s", rec.Code, rec.Body)
	}
	for _, path := range []string{"/start", "/stop"} {
		if rec := l.owner.do(http.MethodPost, base+path, map[string]string{}); rec.Code != http.StatusInternalServerError {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	if rec := l.owner.do(http.MethodGet, base+"/live", nil); rec.Code != http.StatusInternalServerError {
		t.Errorf("live: %d %s", rec.Code, rec.Body)
	}
	if _, err := l.svc.Call(context.Background(), 1, l.owner.id, 1, "browser_tabs", json.RawMessage(`{}`)); !refusedWith(err, http.StatusInternalServerError, "") {
		t.Errorf("a tool: %v", err)
	}
	if l.serverTouched() {
		t.Fatal("the server's browser was reached")
	}
}

func TestAnAccessTokenGetsNoComputerMetadata(t *testing.T) {
	l := newLocEnv(t)
	n := l.node(l.owner.id, l.ws)
	l.choose(n)
	r := httptest.NewRequest(http.MethodGet, base, nil)
	r.Header.Set("Authorization", "Bearer "+auth.AccessTokenPrefix+"x")
	r.AddCookie(l.owner.cookie)
	rec := httptest.NewRecorder()
	l.h.ServeHTTP(rec, r)
	if rec.Code != http.StatusForbidden || codeOf(t, rec) != "token_refused" || strings.Contains(rec.Body.String(), "laptop") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

type onceServer struct {
	Locations
	mu    sync.Mutex
	calls int
}

func (o *onceServer) BrowserLocation(ctx context.Context, user int64) (browser.Location, error) {
	o.mu.Lock()
	o.calls++
	first := o.calls == 1
	o.mu.Unlock()
	if first {
		return browser.Location{Kind: browser.OnServer}, nil
	}
	return o.Locations.BrowserLocation(ctx, user)
}

func TestALiveViewIsRefusedWhenTheChoiceMovesBeforeItOpens(t *testing.T) {
	l := newLocEnv(t)
	n := l.node(l.owner.id, l.ws)
	l.choose(n)
	l.svc.WithLocations(&onceServer{Locations: l.nodes})
	rec := l.owner.do(http.MethodGet, base+"/live", nil)
	if rec.Code != http.StatusConflict || codeOf(t, rec) != "browser_on_computer" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if l.serverTouched() || len(l.b.lives) != 0 {
		t.Fatal("the server's browser was reached")
	}
}

func TestALiveViewIsRefusedWhenTheChoiceMovesDuringTheAccountLookup(t *testing.T) {
	l := newLocEnv(t)
	n := l.node(l.owner.id, l.ws)
	l.svc.account = func(ctx context.Context, user int64) (cliowner.Account, error) {
		l.choose(n)
		return testAccount(ctx, user)
	}
	rec := l.owner.do(http.MethodGet, base+"/live", nil)
	if rec.Code != http.StatusConflict || codeOf(t, rec) != "browser_on_computer" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if len(l.b.lives) != 0 {
		t.Fatal("the live view of the server's browser was opened after the choice committed")
	}
}

type movesBackAfterTheFirstRead struct {
	Locations
	once sync.Once
}

func (m *movesBackAfterTheFirstRead) BrowserLocation(ctx context.Context, user int64) (browser.Location, error) {
	loc, err := m.Locations.BrowserLocation(ctx, user)
	m.once.Do(func() { _ = m.ChooseBrowserServer(ctx, user) })
	return loc, err
}

func TestStatusIsOneReadOfTheChoice(t *testing.T) {
	l := newLocEnv(t)
	n := l.node(l.owner.id, l.ws)
	l.choose(n)
	l.svc.WithLocations(&movesBackAfterTheFirstRead{Locations: l.nodes})
	st := decode[Status](t, l.owner.do(http.MethodGet, base, nil))
	if st.Location == nil || st.Location.Kind != browser.OnComputer {
		t.Fatalf("status %+v", st)
	}
	if st.Enabled || len(st.Browsers) != 0 || st.ReasonCode != apierr.CodeBrowserOnComputer {
		t.Fatalf("a computer choice was reported beside the server's browsers: %+v", st)
	}
	if l.serverTouched() {
		t.Fatal("the server's browser was reached")
	}
}

func TestTheOperatorsSwitchComesBeforeAComputerChoice(t *testing.T) {
	l := newLocEnv(t)
	n := l.node(l.owner.id, l.ws)
	l.choose(n)
	l.svc.b = nil
	st := decode[Status](t, l.owner.do(http.MethodGet, base, nil))
	if st.ReasonCode != apierr.CodeBrowserOff || st.Location == nil || st.Location.Kind != browser.OnComputer {
		t.Fatalf("status %+v", st)
	}
	for _, path := range []string{"/start", "/stop"} {
		if rec := l.owner.do(http.MethodPost, base+path, map[string]string{}); rec.Code != http.StatusConflict || codeOf(t, rec) != "browser_off" {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	if rec := l.owner.do(http.MethodGet, base+"/live", nil); rec.Code != http.StatusConflict || codeOf(t, rec) != "browser_off" {
		t.Errorf("live: %d %s", rec.Code, rec.Body)
	}
	if _, err := l.svc.Call(context.Background(), 1, l.owner.id, 1, "browser_tabs", json.RawMessage(`{}`)); !refusedWith(err, http.StatusConflict, "") || refusalCode(err) != apierr.CodeBrowserOff {
		t.Errorf("a tool: %v (code %q)", err, refusalCode(err))
	}
}

type commitsWhileOpening struct {
	browser.Browsers
	during func()
}

func (c commitsWhileOpening) OpenLive(ctx context.Context, a cliowner.Account, opts ...browser.StartOption) (io.ReadWriteCloser, error) {
	c.during()
	return c.Browsers.OpenLive(ctx, a, opts...)
}

func TestALiveViewIsRefusedWhenTheChoiceMovesWhileTheConnectionOpens(t *testing.T) {
	l := newLocEnv(t)
	n := l.node(l.owner.id, l.ws)
	expect(t, l.owner.do(http.MethodPost, base+"/start", map[string]string{}), http.StatusOK)
	l.svc.b = commitsWhileOpening{Browsers: l.b, during: func() { l.choose(n) }}
	rec := l.owner.do(http.MethodGet, base+"/live", nil)
	if rec.Code != http.StatusConflict || codeOf(t, rec) != "browser_on_computer" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}
