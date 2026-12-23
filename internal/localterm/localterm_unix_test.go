//go:build linux || darwin

package localterm

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/deskterm"
	"taskto.ai/taskto/internal/serverkey"
	"taskto.ai/taskto/internal/shellterm"
)

const (
	password   = "correct horse battery"
	setupToken = "setup-token"
	route      = "/api/me/local-terminals"
	patience   = 20 * time.Second
)

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == shellterm.HelperArg {
		os.Exit(shellterm.RunHelper())
	}
	os.Exit(m.Run())
}

type clock struct{ ahead atomic.Int64 }

func (c *clock) now() time.Time { return time.Now().Add(time.Duration(c.ahead.Load())) }

type world struct {
	t      *testing.T
	db     *sql.DB
	svc    *Service
	mux    http.Handler
	srv    *httptest.Server
	home   string
	listed string
	clock  *clock
	person *browser
}

type browser struct {
	w       *world
	cookies []*http.Cookie
}

func newWorld(t *testing.T) *world {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	sqlDB, err := db.Open(ctx, filepath.Join(dir, db.FileName))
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
	w := &world{t: t, db: sqlDB, home: realDir(t), listed: realDir(t), clock: &clock{}}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	w.svc, err = New(sqlDB, Options{
		Shell: shellterm.Config{
			Exe: exe, Account: shellterm.Account{Name: "ana", Home: w.home, Shell: "/bin/sh"},
			Path: "/usr/bin:/bin", Lang: "C", TempDir: os.TempDir(), Now: w.clock.now, Check: 20 * time.Millisecond,
		},
		Folders: []string{w.listed},
		Every:   20 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.svc.Close)
	accounts := auth.New(sqlDB, auth.Options{HashParams: auth.Params{Memory: 64, Time: 1, Threads: 1}, SetupToken: setupToken, InsecureCookies: true, Key: key})
	mux := http.NewServeMux()
	accounts.Routes(mux)
	w.svc.Routes(mux, accounts)
	w.mux = mux
	w.srv = httptest.NewServer(mux)
	t.Cleanup(w.srv.Close)
	w.person = w.browser()
	w.person.must(http.StatusCreated, "POST", "/api/setup", map[string]any{"email": "ana@example.com", "name": "Ana", "password": password, "workspace_name": "Home", "setup_token": setupToken}, nil)
	return w
}

func realDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func (w *world) browser() *browser {
	return &browser{w: w}
}

func (w *world) anotherLogin() *browser {
	b := w.browser()
	b.must(http.StatusOK, "POST", "/api/login", map[string]any{"email": "ana@example.com", "password": password}, nil)
	return b
}

func (w *world) secondAccount() {
	w.t.Helper()
	var me struct {
		Workspaces []struct{ ID int64 }
	}
	w.person.must(http.StatusOK, "GET", "/api/me", nil, &me)
	var invite struct{ Token string }
	w.person.must(http.StatusCreated, "POST", fmt.Sprintf("/api/workspaces/%d/invites", me.Workspaces[0].ID), map[string]any{"email": "bo@example.com", "role": "member"}, &invite)
	w.browser().must(http.StatusCreated, "POST", "/api/invites/accept", map[string]any{"token": invite.Token, "name": "Bo", "password": password}, nil)
}

func (b *browser) request(method, path string, body any) *http.Request {
	var in io.Reader
	switch v := body.(type) {
	case nil:
	case string:
		in = strings.NewReader(v)
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			b.w.t.Fatal(err)
		}
		in = bytes.NewReader(raw)
	}
	r, err := http.NewRequestWithContext(b.w.t.Context(), method, b.w.srv.URL+path, in)
	if err != nil {
		b.w.t.Fatal(err)
	}
	r.Header.Set("Origin", b.w.srv.URL)
	for _, c := range b.cookies {
		r.AddCookie(c)
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	return r
}

func (b *browser) send(r *http.Request) (int, string) {
	b.w.t.Helper()
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		b.w.t.Fatal(err)
	}
	if set := res.Cookies(); len(set) != 0 {
		b.cookies = set
	}
	defer func() { _ = res.Body.Close() }()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(raw)
}

func (b *browser) must(status int, method, path string, body, out any) {
	b.w.t.Helper()
	got, raw := b.send(b.request(method, path, body))
	if got != status {
		b.w.t.Fatalf("%s %s: %d %s, want %d", method, path, got, raw, status)
	}
	if out != nil {
		if err := json.Unmarshal([]byte(raw), out); err != nil {
			b.w.t.Fatal(err)
		}
	}
}

func (b *browser) refused(status int, code string, r *http.Request) {
	b.w.t.Helper()
	got, raw := b.send(r)
	var e struct{ Code string }
	_ = json.Unmarshal([]byte(raw), &e)
	if got != status || e.Code != code {
		b.w.t.Errorf("%s %s: %d %s, want %d %s", r.Method, r.URL.Path, got, raw, status, code)
	}
}

func opening(folder string, more ...string) map[string]any {
	body := map[string]any{"folder": folder, "cols": 80, "rows": 24}
	if len(more) == 1 {
		body["password"] = more[0]
	}
	return body
}

func (b *browser) list() List {
	b.w.t.Helper()
	var l List
	b.must(http.StatusOK, "GET", route, nil, &l)
	return l
}

func (b *browser) open(folder string) string {
	b.w.t.Helper()
	body := opening(folder)
	if b.list().PasswordNeeded {
		body["password"] = password
	}
	var o Opened
	b.must(http.StatusCreated, "POST", route, body, &o)
	return o.ID
}

type screen struct {
	t  *testing.T
	ws *websocket.Conn

	mu   sync.Mutex
	seen string
	last deskterm.Event
	over chan struct{}
}

func (b *browser) dial(id string, change func(*websocket.Config)) (*websocket.Conn, error) {
	at, err := url.Parse(b.w.srv.URL)
	if err != nil {
		b.w.t.Fatal(err)
	}
	c, err := websocket.NewConfig("ws://"+at.Host+route+"/"+id+"/live", b.w.srv.URL)
	if err != nil {
		b.w.t.Fatal(err)
	}
	for _, cookie := range b.cookies {
		c.Header.Add("Cookie", cookie.Name+"="+cookie.Value)
	}
	if change != nil {
		change(c)
	}
	return websocket.DialConfig(c)
}

func (b *browser) attach(id string) *screen {
	b.w.t.Helper()
	ws, err := b.dial(id, nil)
	if err != nil {
		b.w.t.Fatal(err)
	}
	s := &screen{t: b.w.t, ws: ws, over: make(chan struct{})}
	b.w.t.Cleanup(func() { _ = ws.Close() })
	s.send(map[string]any{"op": "attach", "after": 0, "cols": 80, "rows": 24})
	go func() {
		defer close(s.over)
		for {
			var e deskterm.Event
			if websocket.JSON.Receive(ws, &e) != nil {
				return
			}
			s.mu.Lock()
			s.last = e
			s.seen += string(e.Data)
			s.mu.Unlock()
		}
	}()
	return s
}

func (s *screen) send(v any) {
	s.t.Helper()
	if err := websocket.JSON.Send(s.ws, v); err != nil {
		s.t.Fatal(err)
	}
}

func (s *screen) run(command string) { s.send(map[string]any{"op": "input", "data": command + "\n"}) }

func (s *screen) shows(text string) string {
	s.t.Helper()
	var seen string
	eventually(s.t, "the screen shows "+text, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		seen = s.seen
		return strings.Contains(seen, text)
	})
	return seen
}

func (s *screen) ends() deskterm.Event {
	s.t.Helper()
	select {
	case <-s.over:
	case <-time.After(patience):
		s.t.Fatal("the connection stayed open")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(patience); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("never happened: %s", what)
}

func (w *world) events() []string {
	w.t.Helper()
	rows, err := w.db.Query(`SELECT action || ' ' || details FROM audit_events WHERE action LIKE 'local_terminal_%' ORDER BY id`)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		w.t.Fatal(err)
	}
	return out
}

func (w *world) recorded(want ...string) {
	w.t.Helper()
	var got []string
	eventually(w.t, fmt.Sprintf("the audit log has %q", want), func() bool {
		got = w.events()
		return len(got) >= len(want)
	})
	if !slices.Equal(got, want) {
		w.t.Fatalf("events %q, want %q", got, want)
	}
}

func (w *world) nothingOpened() {
	w.t.Helper()
	if e, n := w.events(), len(w.svc.engine.Running()); len(e) != 0 || n != 0 {
		w.t.Errorf("a refused request left %d shells and the events %q", n, e)
	}
}

const opened = "local_terminal_opened {}"

func endedBy(reason string, minutes int) string {
	return fmt.Sprintf(`local_terminal_ended {"minutes":%d,"reason":%q}`, minutes, reason)
}

func TestAPersonAtThisMachineOpensAShellWhereTheyChose(t *testing.T) {
	w := newWorld(t)
	l := w.person.list()
	want := []Folder{{"home", w.home}, {idOf(w.listed), w.listed}}
	if !l.Enabled || !l.PasswordNeeded || !slices.Equal(l.Folders, want) || len(l.Terminals) != 0 {
		t.Fatalf("%+v", l)
	}
	id := w.person.open(idOf(w.listed))
	s := w.person.attach(id)
	s.run("echo at=$(pwd)=")
	s.shows("at=" + w.listed + "=")
	s.run("cd .. && echo up=$(pwd)=")
	s.shows("up=" + filepath.Dir(w.listed) + "=")
	if l := w.person.list(); l.PasswordNeeded || len(l.Terminals) != 1 || l.Terminals[0].ID != id || l.Terminals[0].Folder != idOf(w.listed) {
		t.Fatalf("%+v", l)
	}
	w.clock.ahead.Store(int64(3 * time.Minute))
	s.send(map[string]any{"op": "close"})
	w.recorded(opened, endedBy("closed", 3))
	home := w.person.attach(w.person.open("home"))
	home.run("echo at=$(pwd)=; exit")
	home.shows("at=" + w.home + "=")
	if e := home.ends(); e.Type != "ended" || e.Reason != deskterm.Exited {
		t.Fatalf("%+v", e)
	}
}

func TestTheEnvironmentIsClosedAndNothingTypedOrShownIsKept(t *testing.T) {
	var logged lockedBuffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(before) })
	t.Setenv("TASKTO_PLANTED", "planted-secret")
	t.Setenv("ANTHROPIC_API_KEY", "planted-secret")
	w := newWorld(t)
	s := w.person.attach(w.person.open("home"))
	s.run("env | cut -d= -f1 | sort | tr '\\n' ' '; echo typed-mark''er")
	seen := s.shows("typed-marker")
	if strings.Contains(seen, "PLANTED") || strings.Contains(seen, "API_KEY") {
		t.Errorf("the shell has the server's variables: %q", seen)
	}
	for _, name := range []string{"HOME", "PATH", "TERM"} {
		if !strings.Contains(seen, name+" ") {
			t.Errorf("the shell has no %s: %q", name, seen)
		}
	}
	s.send(map[string]any{"op": "close"})
	w.recorded(opened, endedBy("closed", 0))
	var file string
	if err := w.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&file); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{file, file + "-wal"} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte("typed-mark")) {
			t.Errorf("%s holds what was typed or shown", filepath.Base(path))
		}
	}
	if strings.Contains(logged.String(), "typed-mark") {
		t.Error("the log holds what was typed or shown")
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func TestOnlyABrowserOnThisMachineIsAnswered(t *testing.T) {
	w := newWorld(t)
	port := w.srv.URL[strings.LastIndex(w.srv.URL, ":"):]
	changes := map[string]struct {
		code   string
		change func(*http.Request)
	}{
		"a public name":     {"local_terminal_elsewhere", func(r *http.Request) { named(r, "tasks.example") }},
		"a rebound name":    {"local_terminal_elsewhere", func(r *http.Request) { named(r, "localhost.evil.example"+port) }},
		"a network address": {"local_terminal_elsewhere", func(r *http.Request) { named(r, "192.0.2.7"+port) }},
		"another origin":    {"cross_origin", func(r *http.Request) { r.Header.Set("Origin", "http://localhost:1") }},
		"https":             {"cross_origin", func(r *http.Request) { r.Header.Set("Origin", "https://"+r.URL.Host) }},
		"no origin":         {"cross_origin", func(r *http.Request) { r.Header.Del("Origin") }},
		"an access token":   {"token_refused", func(r *http.Request) { r.Header.Set("Authorization", "Bearer x") }},
	}
	for _, name := range proxyHeaders {
		changes["a proxy's "+name] = struct {
			code   string
			change func(*http.Request)
		}{"local_terminal_elsewhere", func(r *http.Request) { r.Header.Set(name, "127.0.0.1") }}
	}
	for name, c := range changes {
		t.Run(name, func(t *testing.T) {
			for _, r := range []*http.Request{w.person.request("POST", route, opening("home", password)), w.person.request("GET", route+"/x/live", nil), w.person.request("DELETE", route+"/x", nil)} {
				c.change(r)
				w.person.refused(http.StatusForbidden, c.code, r)
			}
			if c.code != "local_terminal_elsewhere" {
				return
			}
			r := w.person.request("GET", route, nil)
			c.change(r)
			if status, body := w.person.send(r); status != http.StatusOK || strings.Contains(body, w.home) || !strings.Contains(body, `"enabled":false`) {
				t.Errorf("the list: %d %s", status, body)
			}
		})
	}
	w.nothingOpened()
	for _, host := range []string{"localhost" + port, "127.0.0.1" + port, "[::1]" + port} {
		r := w.person.request("GET", route, nil)
		r.Host = host
		if _, body := w.person.send(r); !strings.Contains(body, `"enabled":true`) {
			t.Errorf("%s: %s", host, body)
		}
	}
}

func named(r *http.Request, host string) {
	r.Host = host
	r.Header.Set("Origin", "http://"+host)
}

func TestARequestFromAnotherAddressIsRefused(t *testing.T) {
	w := newWorld(t)
	r := w.person.request("POST", route, opening("home", password))
	r.RemoteAddr = net.JoinHostPort("192.0.2.7", "4000")
	rec := httptest.NewRecorder()
	w.mux.ServeHTTP(rec, r)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "local_terminal_elsewhere") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	w.nothingOpened()
}

func TestASecondAccountEndsTheShellsAndOpensNoMore(t *testing.T) {
	w := newWorld(t)
	id := w.person.open("home")
	s := w.person.attach(id)
	s.shows("")
	w.secondAccount()
	if e := s.ends(); e.Type != "ended" || e.Reason != deskterm.AnotherAccount {
		t.Errorf("the screen was told %+v", e)
	}
	w.recorded(opened, endedBy("another_account", 0))
	w.person.refused(http.StatusConflict, "local_terminal_shared", w.person.request("POST", route, opening("home", password)))
	w.person.refused(http.StatusConflict, "local_terminal_shared", w.person.request("GET", route+"/"+id+"/live", nil))
	if l := w.person.list(); l.Enabled || len(l.Folders) != 0 || len(l.Terminals) != 0 {
		t.Errorf("%+v", l)
	}
	w.recorded(opened, endedBy("another_account", 0))
	if n := len(w.svc.engine.Running()); n != 0 {
		t.Errorf("%d shells still run", n)
	}
}

func TestTheSecondAccountIsAlsoSeenInsideTheOpening(t *testing.T) {
	w := newWorld(t)
	w.secondAccount()
	tx, err := w.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := recordOpened(t.Context(), tx, 1); !errors.Is(err, errShared) {
		t.Fatalf("%v", err)
	}
}

func TestThePasswordIsAskedOnceForEachSignIn(t *testing.T) {
	w := newWorld(t)
	w.person.refused(http.StatusForbidden, "local_terminal_password", w.person.request("POST", route, opening("home")))
	if status, body := w.person.send(w.person.request("POST", route, opening("home", "wrong password"))); status < 400 {
		t.Errorf("a wrong password: %d %s", status, body)
	}
	w.nothingOpened()
	if !w.person.list().PasswordNeeded {
		t.Error("a refused password counted")
	}
	w.person.must(http.StatusCreated, "POST", route, opening("home", password), nil)
	w.person.must(http.StatusCreated, "POST", route, opening("home"), nil)
	other := w.anotherLogin()
	if !other.list().PasswordNeeded {
		t.Error("another sign-in needs no password")
	}
	other.refused(http.StatusForbidden, "local_terminal_password", other.request("POST", route, opening("home")))
}

func TestAnotherSignInSeesAndReachesNoTerminal(t *testing.T) {
	w := newWorld(t)
	id := w.person.open("home")
	other := w.anotherLogin()
	if l := other.list(); len(l.Terminals) != 0 {
		t.Errorf("%+v", l)
	}
	if e := other.attach(id).ends(); e.Type != "gone" {
		t.Errorf("%+v", e)
	}
	other.refused(http.StatusNotFound, "not_found", other.request("DELETE", route+"/"+id, nil))
	s := w.person.attach(id)
	s.run("echo still-''here")
	s.shows("still-here")
}

func TestAPersonEndsATerminalWithoutBeingAttached(t *testing.T) {
	w := newWorld(t)
	id := w.person.open("home")
	w.person.must(http.StatusNoContent, "DELETE", route+"/"+id, nil, nil)
	w.recorded(opened, endedBy("closed", 0))
	if n := len(w.svc.engine.Running()); n != 0 {
		t.Errorf("%d shells still run", n)
	}
	w.person.refused(http.StatusNotFound, "not_found", w.person.request("DELETE", route+"/"+id, nil))
}

func TestSigningOutEndsTheShell(t *testing.T) {
	w := newWorld(t)
	w.person.open("home")
	w.person.must(http.StatusNoContent, "POST", "/api/logout", nil, nil)
	w.recorded(opened, endedBy("signed_out", 0))
	if n := len(w.svc.engine.Running()); n != 0 {
		t.Errorf("%d shells still run", n)
	}
}

func TestAShellEndsWhenIdleAndAfterEightHours(t *testing.T) {
	w := newWorld(t)
	w.person.open("home")
	w.clock.ahead.Store(int64(shellterm.IdleLimit))
	w.recorded(opened, endedBy("idle", 30))
	w.person.open("home")
	w.clock.ahead.Add(int64(shellterm.TotalLimit))
	w.recorded(opened, endedBy("idle", 30), opened, endedBy("expired", 480))
}

func TestStoppingTheServerEndsTheShellsAndRecordsIt(t *testing.T) {
	w := newWorld(t)
	w.person.open("home")
	w.svc.Close()
	if got, want := w.events(), []string{opened, endedBy("server_stopped", 0)}; !slices.Equal(got, want) {
		t.Errorf("events %q, want %q", got, want)
	}
	if n := len(w.svc.engine.Running()); n != 0 {
		t.Errorf("%d shells still run", n)
	}
}

func TestAPageHearsThatTheServerStoppedBeforeCloseReturns(t *testing.T) {
	w := newWorld(t)
	page := w.person.attach(w.person.open("home"))
	page.run("echo at-$((6*7))")
	page.shows("at-42")
	w.svc.Close()
	w.srv.CloseClientConnections()
	http.DefaultClient.CloseIdleConnections()
	if e := page.ends(); e.Reason != deskterm.ServerStopped {
		t.Errorf("%+v", e)
	}
	w.person.refused(http.StatusServiceUnavailable, "local_terminal_start", w.person.request("POST", route, opening("home")))
}

func TestAnEndingIsRecordedOnceTheDatabaseTakesItAgain(t *testing.T) {
	w := newWorld(t)
	w.person.open("home")
	if _, err := w.db.Exec(`CREATE TRIGGER no_ending BEFORE INSERT ON audit_events WHEN NEW.action = 'local_terminal_ended' BEGIN SELECT RAISE(ABORT, 'no audit'); END`); err != nil {
		t.Fatal(err)
	}
	w.person.must(http.StatusNoContent, "POST", "/api/logout", nil, nil)
	eventually(t, "the shell ends", func() bool { return len(w.svc.engine.Running()) == 0 })
	time.Sleep(recordRetry)
	if _, err := w.db.Exec(`DROP TRIGGER no_ending`); err != nil {
		t.Fatal(err)
	}
	w.recorded(opened, endedBy("signed_out", 0))
}

func TestOnlyASignInThatIsGoneIsAnsweredAsSignedOut(t *testing.T) {
	w := newWorld(t)
	accounts := auth.New(w.db, auth.Options{HashParams: auth.Params{Memory: 64, Time: 1, Threads: 1}, InsecureCookies: true, Key: mustKey(t)})
	r := w.person.request("GET", route, nil)
	login, err := accounts.SessionPublicID(r)
	if err != nil || login == "" {
		t.Fatalf("%q, %v", login, err)
	}
	if err := lostLogin(accounts, r, deskterm.Owner{Login: login}); !errors.Is(err, errUnread) {
		t.Errorf("a sign-in that is still there: %v", err)
	}
	if err := lostLogin(accounts, r, deskterm.Owner{Login: "another"}); !errors.Is(err, deskterm.ErrLogin) {
		t.Errorf("a sign-in that is gone: %v", err)
	}
}

func TestARequestNamesOnlyAFolderOfTheList(t *testing.T) {
	w := newWorld(t)
	for _, folder := range []string{"", w.home, w.listed, "/", "../" + filepath.Base(w.listed), idOf("/")} {
		w.person.refused(http.StatusConflict, "local_terminal_folder", w.person.request("POST", route, opening(folder, password)))
	}
	for _, field := range []string{"path", "program", "command", "env", "args", "shell", "user"} {
		body := opening("home", password)
		body[field] = "x"
		w.person.refused(http.StatusBadRequest, "invalid_json", w.person.request("POST", route, body))
	}
	big := opening("home", password)
	big["cols"] = 1001
	w.person.refused(http.StatusBadRequest, "bad_request", w.person.request("POST", route, big))
	w.nothingOpened()
}

func TestAFolderThatIsGoneOrSwappedStartsNothingElsewhere(t *testing.T) {
	w := newWorld(t)
	moved := w.listed + "-moved"
	if err := os.Rename(w.listed, moved); err != nil {
		t.Fatal(err)
	}
	ask := func() {
		t.Helper()
		w.person.refused(http.StatusConflict, "local_terminal_folder", w.person.request("POST", route, opening(idOf(w.listed), password)))
	}
	ask()
	if err := os.Symlink(moved, w.listed); err != nil {
		t.Fatal(err)
	}
	ask()
	w.nothingOpened()
}

func TestAtMostFourShellsAreOpen(t *testing.T) {
	w := newWorld(t)
	for range shellterm.MaxOpen {
		w.person.open("home")
	}
	w.person.refused(http.StatusConflict, "local_terminal_limit", w.person.request("POST", route, opening("home")))
	if n := len(w.events()); n != shellterm.MaxOpen {
		t.Errorf("%d events", n)
	}
}

func TestNoShellExistsWithoutItsAuditEvent(t *testing.T) {
	w := newWorld(t)
	if _, err := w.db.Exec(`CREATE TRIGGER no_audit BEFORE INSERT ON audit_events WHEN NEW.action = 'local_terminal_opened' BEGIN SELECT RAISE(ABORT, 'no audit'); END`); err != nil {
		t.Fatal(err)
	}
	w.person.refused(http.StatusInternalServerError, "local_terminal_start", w.person.request("POST", route, opening("home", password)))
	w.nothingOpened()
}

func TestAShellThatDidNotStartIsRecorded(t *testing.T) {
	w := newWorld(t)
	w.svc.engine.Close()
	w.person.refused(http.StatusInternalServerError, "local_terminal_start", w.person.request("POST", route, opening("home", password)))
	w.recorded(opened, endedBy("not_started", 0))
}

func TestWithTheSettingOffThereIsNoTerminal(t *testing.T) {
	w := newWorld(t)
	accounts := auth.New(w.db, auth.Options{HashParams: auth.Params{Memory: 64, Time: 1, Threads: 1}, InsecureCookies: true, Key: mustKey(t)})
	mux := http.NewServeMux()
	(*Service)(nil).Routes(mux, accounts)
	for _, c := range []struct {
		r      *http.Request
		status int
		says   string
	}{
		{w.person.request("GET", route, nil), http.StatusOK, `{"enabled":false,"password_needed":false,"folders":[],"terminals":[]}`},
		{w.person.request("POST", route, opening("home", password)), http.StatusNotFound, "not_found"},
		{w.person.request("GET", route+"/x/live", nil), http.StatusNotFound, "not_found"},
	} {
		c.r.RemoteAddr = "127.0.0.1:4000"
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, c.r)
		if rec.Code != c.status || !strings.Contains(rec.Body.String(), c.says) {
			t.Errorf("%s %s: %d %s", c.r.Method, c.r.URL.Path, rec.Code, rec.Body)
		}
	}
}

func mustKey(t *testing.T) *serverkey.Key {
	t.Helper()
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestNoToolOfAnAgentNamesATerminal(t *testing.T) {
	raw, err := os.ReadFile("../agenttools/tools.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) == 0 || strings.Contains(strings.ToLower(string(raw)), "terminal") {
		t.Error("tools.json names a terminal: no agent may open, read or type into one")
	}
}
