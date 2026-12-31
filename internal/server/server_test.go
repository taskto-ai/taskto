package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/readiness"
	"taskto.ai/taskto/internal/search"
	"taskto.ai/taskto/internal/serverkey"
)

var webApp = fstest.MapFS{
	"manifest.webmanifest": {Data: []byte(`{"id":"/","name":"taskto.ai","short_name":"taskto","start_url":"/","scope":"/","icons":[{"src":"/icons/icon-192.png"}]}`)},
	"index.html":           {Data: []byte("<!doctype html><title>web app</title>")},
	"assets/main-abc.js":   {Data: []byte("console.log(1)")},
}

func openDB(t *testing.T) *sql.DB {
	t.Helper()
	sqlDB, err := db.Open(context.Background(), filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return sqlDB
}

func newHandler(t *testing.T, sqlDB *sql.DB, opts Options) http.Handler {
	t.Helper()
	if opts.WebUI == nil {
		opts.WebUI = webApp
	}
	h, err := New("test", sqlDB, opts)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func get(h http.Handler, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

func healthBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}
	var body map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	return body
}

func TestHealthz(t *testing.T) {
	rec := get(newHandler(t, openDB(t), Options{}), "/healthz")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	body := healthBody(t, rec)
	if body["status"] != "ok" || body["version"] != "test" || body["database"] != "ok" {
		t.Fatalf("body = %v, want status ok, version test and database ok", body)
	}
}

func TestHealthzWithTheDatabaseDown(t *testing.T) {
	sqlDB := openDB(t)
	h := newHandler(t, sqlDB, Options{})
	_ = sqlDB.Close()

	rec := get(h, "/healthz")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
	body := healthBody(t, rec)
	if body["status"] != "unavailable" || body["version"] != "test" || body["database"] != "unreachable" {
		t.Fatalf("body = %v, want status unavailable, version test and database unreachable", body)
	}
}

func TestHealthzReportsTheAgentRuntime(t *testing.T) {
	sqlDB := openDB(t)
	if body := healthBody(t, get(newHandler(t, sqlDB, Options{}), "/healthz")); body["agent"] != "off" {
		t.Fatalf("agent = %q with no agent runtime, want off", body["agent"])
	}
	for _, state := range []string{"starting", "ready", "stopped"} {
		rec := get(newHandler(t, sqlDB, Options{AgentState: func() string { return state }}), "/healthz")
		if body := healthBody(t, rec); rec.Code != http.StatusOK || body["agent"] != state || body["status"] != "ok" {
			t.Fatalf("healthz with the agent runtime %s = %d %v, want 200, status ok and agent %s", state, rec.Code, body, state)
		}
	}
}

func TestHealthzSaysWhenARunningAgentWillBeOffAfterTheNextStart(t *testing.T) {
	sqlDB := openDB(t)
	for _, tc := range []struct {
		state string
		off   bool
		want  any
	}{{"ready", true, "off"}, {"ready", false, nil}, {"off", true, nil}} {
		h := newHandler(t, sqlDB, Options{AgentState: func() string { return tc.state }, AgentOffNext: func() bool { return tc.off }})
		if got := healthBody(t, get(h, "/healthz"))["agent_after_restart"]; got != tc.want {
			t.Errorf("%+v: %v", tc, got)
		}
	}
}

func TestUnknownAPIRouteIs404(t *testing.T) {
	h := newHandler(t, openDB(t), Options{})
	for _, p := range []string{"/api", "/api/", "/api/nope", "/api/apps/expenses/surface"} {
		if rec := get(h, p); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", p, rec.Code)
		}
	}
}

func TestWebAppAndSPAFallback(t *testing.T) {
	h := newHandler(t, openDB(t), Options{})
	for _, p := range []string{"/", "/boards/7", "/apis", "/healthz/more"} {
		rec := get(h, p)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<title>web app</title>") {
			t.Errorf("GET %s = %d %q, want the web app's index.html", p, rec.Code, rec.Body.String())
		}
	}
	rec := get(h, "/assets/main-abc.js")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "javascript") {
		t.Fatalf("GET asset = %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}

func TestEmbeddedWebAppByDefault(t *testing.T) {
	h, err := New("test", openDB(t), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if rec := get(h, "/"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "taskto.ai") {
		t.Fatalf("GET / = %d %q", rec.Code, rec.Body.String())
	}
}

func TestAccountSpaceRoutesAndCSRFAreMounted(t *testing.T) {
	sqlDB := openDB(t)
	if _, err := dbtest.Migrate(context.Background(), sqlDB); err != nil {
		t.Fatal(err)
	}
	h := newHandler(t, sqlDB, Options{})

	rec := get(h, "/api/setup")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"needed":true`) {
		t.Fatalf("GET /api/setup = %d %s", rec.Code, rec.Body.String())
	}
	if rec := get(h, "/api/me"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/me = %d, want 401", rec.Code)
	}
	for _, p := range []string{"/api/workspaces/1/spaces", "/api/workspaces/1/spaces/1/boards", "/api/workspaces/1/spaces/1/apps", "/api/workspaces/1/spaces/1/apps/1/surface"} {
		if rec := get(h, p); rec.Code != http.StatusUnauthorized {
			t.Fatalf("GET %s = %d, want 401", p, rec.Code)
		}
	}

	for _, p := range []string{"/api/setup", "/api/login", "/api/workspaces/1/spaces", "/api/workspaces/1/spaces/1/boards", "/api/workspaces/1/spaces/1/apps", "/api/workspaces/1/spaces/1/apps/1/actions", "/api/not-yet-written"} {
		r := httptest.NewRequest(http.MethodPost, p, strings.NewReader(`{}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Sec-Fetch-Site", "cross-site")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != http.StatusForbidden {
			t.Errorf("cross-site POST %s = %d, want 403", p, rec.Code)
		}
	}
}

func TestKnowledgeRoutesNeedADataDirectory(t *testing.T) {
	sqlDB := openDB(t)
	if _, err := dbtest.Migrate(context.Background(), sqlDB); err != nil {
		t.Fatal(err)
	}
	const docs = "/api/workspaces/1/spaces/1/docs"
	if rec := get(newHandler(t, sqlDB, Options{}), docs); rec.Code != http.StatusNotFound {
		t.Fatalf("without a data directory, GET %s = %d, want 404", docs, rec.Code)
	}
	if rec := get(newHandler(t, sqlDB, Options{DataDir: t.TempDir()}), docs); rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET %s = %d, want 401", docs, rec.Code)
	}
}

func TestSearchServesItsKnowledgeBase(t *testing.T) {
	sqlDB := openDB(t)
	if _, err := dbtest.Migrate(context.Background(), sqlDB); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	key, err := serverkey.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	idx := search.New(sqlDB, knowledge.New(dir, knowledge.Options{}), providers.NewStore(sqlDB, key), search.Options{})
	h := newHandler(t, sqlDB, Options{Search: idx})
	for _, p := range []string{"/api/workspaces/1/spaces/1/docs", "/api/workspaces/1/spaces/1/search?q=x", "/api/workspaces/1/search?q=x", "/api/workspaces/1/search/settings"} {
		if rec := get(h, p); rec.Code != http.StatusUnauthorized {
			t.Errorf("GET %s = %d, want 401", p, rec.Code)
		}
	}
	for _, p := range []string{"/api/workspaces/1/spaces/1/search", "/api/workspaces/1/search"} {
		r := httptest.NewRequest(http.MethodPost, p, strings.NewReader(`{"q":"x"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("POST %s = %d, want 401", p, rec.Code)
		}
	}
}

func TestAuditEventsCarryTheClientAddress(t *testing.T) {
	sqlDB := openDB(t)
	if _, err := dbtest.Migrate(context.Background(), sqlDB); err != nil {
		t.Fatal(err)
	}
	const token = "fake-setup-token-for-the-audit-test"
	h := newHandler(t, sqlDB, Options{Auth: auth.Options{SetupToken: token, HashParams: auth.Params{Memory: 64, Time: 1, Threads: 1}}})
	post := func(path string, body map[string]string) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.RemoteAddr = "198.51.100.23:4444"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	if rec := post("/api/setup", map[string]string{"email": "owner@example.com", "name": "Owner", "password": fakePassword,
		"workspace_name": "Home", "setup_token": token}); rec.Code != http.StatusCreated {
		t.Fatalf("setup = %d %s", rec.Code, rec.Body.String())
	}
	if rec := post("/api/login", map[string]string{"email": "owner@example.com", "password": "fake-wrong-password"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("login = %d", rec.Code)
	}
	rows, err := audit.List(context.Background(), sqlDB, audit.Filter{})
	if err != nil || len(rows) != 2 {
		t.Fatalf("events = %+v, %v", rows, err)
	}
	for _, r := range rows {
		if r.ClientAddr == nil || *r.ClientAddr != "198.51.100.23" {
			t.Errorf("%s: client address %v, want 198.51.100.23", r.Action, r.ClientAddr)
		}
	}
	audittest.NoSecrets(t, sqlDB, map[string]string{"setup token": token, "password": fakePassword, "wrong password": "fake-wrong-password"})
}

func TestAPIRepliesCarryTheServersVersion(t *testing.T) {
	h := newHandler(t, openDB(t), Options{})
	for _, target := range []string{"/api/setup", "/api/me", "/api/nothing-here"} {
		if got := get(h, target).Header().Get(versionHeaderName); got != "test" {
			t.Errorf("%s: %s = %q, want test", target, versionHeaderName, got)
		}
	}
}

func TestPagesAndAssetsCarryNoVersionHeader(t *testing.T) {
	h := newHandler(t, openDB(t), Options{})
	for _, target := range []string{"/", "/assets/main-abc.js", "/healthz"} {
		if got := get(h, target).Header().Get(versionHeaderName); got != "" {
			t.Errorf("%s: %s = %q, want none", target, versionHeaderName, got)
		}
	}
}

func readyReply(t *testing.T, h http.Handler) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	rec := get(h, "/healthz/ready")
	var body map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	return rec, body
}

func TestReadyAnswers503UntilEveryStartTaskFinishedThenAlways200(t *testing.T) {
	sqlDB := openDB(t)
	tracker := readiness.New(nil, readiness.StartTasks()...)
	h := newHandler(t, sqlDB, Options{Ready: tracker})

	rec, body := readyReply(t, h)
	if rec.Code != http.StatusServiceUnavailable || body["ready"] != false {
		t.Fatalf("at start: %d %v", rec.Code, body)
	}
	if got, want := body["warming"], []any{"knowledge_counters", "search_sync", "whiteboard_recovery"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("warming = %v, want %v", got, want)
	}
	health := healthBody(t, get(h, "/healthz"))
	if health["status"] != "ok" || health["ready"] != false || len(health["warming"].([]any)) != 3 {
		t.Fatalf("/healthz while warming = %v, want status ok, not ready, three warming", health)
	}

	tracker.Done(readiness.KnowledgeCounters, nil)
	tracker.Done(readiness.SearchSync, nil)
	if rec, body = readyReply(t, h); rec.Code != http.StatusServiceUnavailable || !reflect.DeepEqual(body["warming"], []any{"whiteboard_recovery"}) {
		t.Fatalf("with one task left: %d %v", rec.Code, body)
	}

	tracker.Done(readiness.WhiteboardRecovery, nil)
	for range 3 {
		if rec, body = readyReply(t, h); rec.Code != http.StatusOK || body["ready"] != true || len(body["warming"].([]any)) != 0 || len(body["failed"].([]any)) != 0 {
			t.Fatalf("after every task: %d %v", rec.Code, body)
		}
	}
	if health = healthBody(t, get(h, "/healthz")); health["ready"] != true {
		t.Fatalf("/healthz after warm-up = %v", health)
	}
}

func TestReadyReportsAFailedTaskAndIsReady(t *testing.T) {
	tracker := readiness.New(nil, readiness.StartTasks()...)
	tracker.Done(readiness.KnowledgeCounters, nil)
	tracker.Done(readiness.SearchSync, errors.New("secret path /data/spaces/7 failed"))
	tracker.Done(readiness.WhiteboardRecovery, nil)
	h := newHandler(t, openDB(t), Options{Ready: tracker})
	rec, body := readyReply(t, h)
	if rec.Code != http.StatusOK || body["ready"] != true || !reflect.DeepEqual(body["failed"], []any{"search_sync"}) || len(body["warming"].([]any)) != 0 {
		t.Fatalf("a failed task: %d %v", rec.Code, body)
	}
	if strings.Contains(rec.Body.String(), "/data") || strings.Contains(rec.Body.String(), "secret") {
		t.Fatalf("the readiness reply carries error text: %s", rec.Body.String())
	}
}

func TestReadyIsAnonymousNoStoreAndClosedWords(t *testing.T) {
	tracker := readiness.New(nil, readiness.StartTasks()...)
	h := newHandler(t, openDB(t), Options{Ready: tracker})
	rec, body := readyReply(t, h)
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q", cc)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if len(body) != 3 {
		t.Fatalf("fields = %v, want ready, warming and failed only", body)
	}
	closed := map[string]bool{"knowledge_counters": true, "search_sync": true, "whiteboard_recovery": true}
	for _, key := range []string{"warming", "failed"} {
		for _, w := range body[key].([]any) {
			if !closed[w.(string)] {
				t.Fatalf("%s names %q outside the closed list", key, w)
			}
		}
	}
	post := httptest.NewRecorder()
	h.ServeHTTP(post, httptest.NewRequest(http.MethodPost, "/healthz/ready", nil))
	if post.Code == http.StatusOK {
		t.Fatalf("POST /healthz/ready = %d", post.Code)
	}
}

func TestReadyWritesNothing(t *testing.T) {
	sqlDB := openDB(t)
	h := newHandler(t, sqlDB, Options{Ready: readiness.New(nil, readiness.StartTasks()...)})
	var before, after int64
	if err := sqlDB.QueryRow(`PRAGMA data_version`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	get(h, "/healthz/ready")
	get(h, "/healthz")
	if err := sqlDB.QueryRow(`PRAGMA data_version`).Scan(&after); err != nil || before != after {
		t.Fatalf("data_version %d -> %d (%v)", before, after, err)
	}
}

func TestHealthzIsReadyWithNoTracker(t *testing.T) {
	h := newHandler(t, openDB(t), Options{})
	if body := healthBody(t, get(h, "/healthz")); body["ready"] != true || len(body["warming"].([]any)) != 0 {
		t.Fatalf("body = %v", body)
	}
	if rec, body := readyReply(t, h); rec.Code != http.StatusOK || body["ready"] != true {
		t.Fatalf("/healthz/ready with no tracker: %d %v", rec.Code, body)
	}
}

func TestHealthzWithTheDatabaseDownIsNotReady(t *testing.T) {
	sqlDB := openDB(t)
	h := newHandler(t, sqlDB, Options{})
	_ = sqlDB.Close()
	if body := healthBody(t, get(h, "/healthz")); body["ready"] != false {
		t.Fatalf("body = %v", body)
	}
}
