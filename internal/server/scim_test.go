package server

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/scim"
	"taskto.ai/taskto/internal/serverkey"
)

type scimStack struct {
	*stack
	store *scim.Store
	now   time.Time
}

func newSCIMStack(t *testing.T) *scimStack {
	t.Helper()
	ss := &scimStack{now: time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)}
	ss.stack = newStackDB(t, func(o *Options, sqlDB *sql.DB) {
		key, err := serverkey.Load(o.BackupDataDir)
		if err != nil {
			t.Fatal(err)
		}
		o.Auth.Key = key
		o.SCIMClock = func() time.Time { return ss.now }
		ss.store = scim.NewStore(sqlDB, key)
	})
	return ss
}

func scimTokenPath(ws int64) string { return fmt.Sprintf("/api/workspaces/%d/scim/token", ws) }

func scimConfigPath(ws int64) string {
	return fmt.Sprintf("/scim/v2/workspaces/%d/ServiceProviderConfig", ws)
}

func (s *scimStack) issue(cookie string, ws int64) string {
	s.t.Helper()
	code, body := s.browser(cookie, http.MethodPost, scimTokenPath(ws), nil)
	if code != http.StatusCreated || body["token"] != "set" {
		s.t.Fatalf("issue: %d %v", code, body)
	}
	value, _ := body["value"].(string)
	if !strings.HasPrefix(value, scim.TokenPrefix) {
		s.t.Fatalf("issue: %v", body)
	}
	return value
}

func (s *scimStack) config(ws int64, token string, with ...func(*http.Request)) *httptest.ResponseRecorder {
	s.t.Helper()
	if token != "" {
		with = append([]func(*http.Request){bearer(token)}, with...)
	}
	return s.request(http.MethodGet, scimConfigPath(ws), nil, with...)
}

func (s *scimStack) detail(rec *httptest.ResponseRecorder) string {
	s.t.Helper()
	if ct := rec.Header().Get("Content-Type"); ct != "application/scim+json" {
		s.t.Errorf("content type %q", ct)
	}
	body := decode(rec)
	if fmt.Sprint(body["schemas"]) != "[urn:ietf:params:scim:api:messages:2.0:Error]" || body["status"] != fmt.Sprint(rec.Code) {
		s.t.Errorf("not a SCIM error: %v", body)
	}
	detail, _ := body["detail"].(string)
	return detail
}

func (s *scimStack) events() []string {
	s.t.Helper()
	rows, err := s.db.Query(`SELECT action || ':' || coalesce(workspace_id, 0) || ':' || details || ':' || coalesce(actor_id, 0) || ':' || target_type || ':' || coalesce(target_id, 0) FROM audit_events WHERE action LIKE 'scim_%' ORDER BY id`)
	if err != nil {
		s.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			s.t.Fatal(err)
		}
		out = append(out, v)
	}
	return out
}

func (s *scimStack) sealed(ws int64) string {
	s.t.Helper()
	var sealed []byte
	err := s.db.QueryRow(`SELECT sealed FROM scim_tokens WHERE workspace_id = ?`, ws).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return ""
	}
	if err != nil {
		s.t.Fatal(err)
	}
	return string(sealed)
}

func TestAnAdminMakesRotatesAndRevokesTheTokenAndEachIsAudited(t *testing.T) {
	s := newSCIMStack(t)
	if code, body := s.browser(s.alice.cookie, http.MethodGet, scimTokenPath(s.one), nil); code != http.StatusOK || fmt.Sprint(body) != "map[token:not set]" {
		t.Fatalf("before: %d %v", code, body)
	}
	first := s.issue(s.alice.cookie, s.one)
	if rec := s.config(s.one, first); rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/scim+json" {
		t.Fatalf("first token: %d %s", rec.Code, rec.Body)
	}
	if code, body := s.browser(s.alice.cookie, http.MethodGet, scimTokenPath(s.one), nil); code != http.StatusOK || fmt.Sprint(body) != "map[token:set]" {
		t.Fatalf("after: %d %v", code, body)
	}

	second := s.issue(s.alice.cookie, s.one)
	if second == first {
		t.Fatal("a rotation kept the token")
	}
	rec := s.config(s.one, first)
	if rec.Code != http.StatusUnauthorized || s.detail(rec) != "scim_token_required" {
		t.Fatalf("the old token after a rotation: %d %s", rec.Code, rec.Body)
	}
	if rec := s.config(s.one, second); rec.Code != http.StatusOK {
		t.Fatalf("the new token: %d %s", rec.Code, rec.Body)
	}

	if code, body := s.browser(s.alice.cookie, http.MethodDelete, scimTokenPath(s.one), nil); code != http.StatusOK || fmt.Sprint(body) != "map[token:not set]" {
		t.Fatalf("revoke: %d %v", code, body)
	}
	rec = s.config(s.one, second)
	if rec.Code != http.StatusNotFound || s.detail(rec) != "scim_not_enabled" {
		t.Fatalf("a revoked token: %d %s", rec.Code, rec.Body)
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodDelete, scimTokenPath(s.one), nil); code != http.StatusOK {
		t.Fatalf("a second revoke: %d", code)
	}

	want := []string{"scim_token_created", "scim_token_rotated", "scim_token_revoked"}
	got := s.events()
	if len(got) != len(want) {
		t.Fatalf("audit rows %v", got)
	}
	for i, action := range want {
		if row := fmt.Sprintf("%s:%d:{}:%d:workspace:%d", action, s.one, s.alice.id, s.one); got[i] != row {
			t.Errorf("audit row %d = %q, want %q", i, got[i], row)
		}
	}
}

func TestTheTokenIsNeverReturnedAgainNorKeptInTheClear(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	secret := strings.TrimPrefix(token, scim.TokenPrefix)

	for name, rec := range map[string]*httptest.ResponseRecorder{
		"a status read":        s.request(http.MethodGet, scimTokenPath(s.one), nil, sameOrigin(s.alice.cookie)),
		"a good SCIM call":     s.config(s.one, token),
		"a wrong workspace":    s.config(s.two, token),
		"a wrong token":        s.config(s.one, scim.TokenPrefix+strings.Repeat("a", 43)),
		"a path with no route": s.request(http.MethodGet, fmt.Sprintf("/scim/v2/workspaces/%d/Nothing", s.one), nil, bearer(token)),
	} {
		if name != "a good SCIM call" && strings.Contains(rec.Body.String(), secret) {
			t.Errorf("%s repeats the token: %s", name, rec.Body)
		}
		for header, values := range rec.Header() {
			if strings.Contains(strings.Join(values, ","), secret) {
				t.Errorf("%s: header %s repeats the token", name, header)
			}
		}
	}

	if row := s.sealed(s.one); row == "" || strings.Contains(row, secret) || strings.Contains(row, scim.TokenPrefix) {
		t.Fatal("the stored token is missing or in the clear")
	}
	for _, event := range s.events() {
		if strings.Contains(event, secret) {
			t.Fatalf("audit row holds the token: %q", event)
		}
	}
	var audit string
	if err := s.db.QueryRow(`SELECT group_concat(details || client_addr || action || target_type, '|') FROM audit_events`).Scan(&audit); err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if strings.Contains(audit, secret) {
		t.Fatal("an audit row holds the token")
	}
	s.exec(`CREATE TRIGGER audit_refuses BEFORE INSERT ON audit_events WHEN NEW.action LIKE 'scim_%' BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	rec := s.request(http.MethodPost, scimTokenPath(s.one), nil, sameOrigin(s.alice.cookie))
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("a failed audit write: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(logs.String(), secret) {
		t.Fatalf("a log line holds the token: %s", logs.String())
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(s.dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte(secret)) {
			t.Errorf("%s holds the token in the clear", entry.Name())
		}
	}
}

func TestAFailedAuditWriteKeepsTheOldTokenAndRevokeKeepsItToo(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	before, eventsBefore := s.sealed(s.one), s.events()
	s.exec(`CREATE TRIGGER audit_refuses BEFORE INSERT ON audit_events WHEN NEW.action LIKE 'scim_%' BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	if code, _ := s.browser(s.alice.cookie, http.MethodPost, scimTokenPath(s.one), nil); code != http.StatusInternalServerError {
		t.Fatalf("rotate: %d", code)
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodDelete, scimTokenPath(s.one), nil); code != http.StatusInternalServerError {
		t.Fatalf("revoke: %d", code)
	}
	if s.sealed(s.one) != before || fmt.Sprint(s.events()) != fmt.Sprint(eventsBefore) {
		t.Fatal("a change whose audit write failed was kept")
	}
	if rec := s.config(s.one, token); rec.Code != http.StatusOK {
		t.Fatalf("the token after the failed changes: %d", rec.Code)
	}
}

func TestOnlyAnAdminSessionMayChangeTheTokenAndNothingChangesOtherwise(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	before, eventsBefore := s.sealed(s.one), s.events()
	s.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, s.two, s.carol.id)
	access, _ := s.newToken(s.alice.cookie, s.one, "admin-token")

	for name, tc := range map[string]struct {
		cookie string
		ws     int64
		code   int
	}{
		"a member":                      {s.bob.cookie, s.one, http.StatusForbidden},
		"an outsider":                   {s.bob.cookie, s.two, http.StatusNotFound},
		"an admin of another workspace": {s.carol.cookie, s.one, http.StatusForbidden},
		"nobody":                        {"", s.one, http.StatusUnauthorized},
	} {
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
			code, reply := s.browser(tc.cookie, method, scimTokenPath(tc.ws), nil)
			if code != tc.code || strings.Contains(fmt.Sprint(reply), token) {
				t.Errorf("%s %s: %d %v", name, method, code, reply)
			}
		}
	}
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
		viaToken := s.request(method, scimTokenPath(s.one), nil, bearer(access))
		withSession := s.request(method, scimTokenPath(s.one), nil, sameOrigin(s.alice.cookie), bearer(access))
		for name, rec := range map[string]*httptest.ResponseRecorder{"an access token": viaToken, "an access token beside the session": withSession} {
			if rec.Code != http.StatusForbidden || decode(rec)["code"] != "token_refused" {
				t.Errorf("%s %s: %d %s", name, method, rec.Code, rec.Body)
			}
		}
		viaSCIM := s.request(method, scimTokenPath(s.one), nil, bearer(token))
		if viaSCIM.Code == http.StatusOK || viaSCIM.Code == http.StatusCreated {
			t.Errorf("the SCIM token on the admin route %s: %d", method, viaSCIM.Code)
		}
	}
	if s.sealed(s.one) != before || fmt.Sprint(s.events()) != fmt.Sprint(eventsBefore) {
		t.Fatal("a refused request changed the token or the audit log")
	}
}

func TestADirectChangeByANonAdminChangesNothing(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	before, eventsBefore := s.sealed(s.one), s.events()
	ctx := context.Background()
	if _, err := s.store.Issue(ctx, s.one, s.bob.id); !errors.Is(err, scim.ErrNotAdmin) {
		t.Fatalf("issue by a member: %v", err)
	}
	if err := s.store.Revoke(ctx, s.one, s.bob.id); !errors.Is(err, scim.ErrNotAdmin) {
		t.Fatalf("revoke by a member: %v", err)
	}
	if _, err := s.store.Issue(ctx, s.two, s.bob.id); !errors.Is(err, scim.ErrNotAdmin) {
		t.Fatalf("issue by an outsider: %v", err)
	}
	s.demote(s.alice.id)
	if _, err := s.store.Issue(ctx, s.one, s.alice.id); !errors.Is(err, scim.ErrNotAdmin) {
		t.Fatalf("issue by an admin who lost the role: %v", err)
	}
	if s.sealed(s.one) != before || fmt.Sprint(s.events()) != fmt.Sprint(eventsBefore) {
		t.Fatal("a refused change was written")
	}
	if rec := s.config(s.one, token); rec.Code != http.StatusOK {
		t.Fatalf("the token after the refused changes: %d", rec.Code)
	}
}

func TestATokenActsOnlyOnItsOwnWorkspace(t *testing.T) {
	s := newSCIMStack(t)
	first := s.issue(s.alice.cookie, s.one)

	rec := s.config(s.two, first)
	if rec.Code != http.StatusNotFound || s.detail(rec) != "scim_not_enabled" {
		t.Fatalf("a token on a workspace with none: %d %s", rec.Code, rec.Body)
	}
	second := s.issue(s.alice.cookie, s.two)
	if rec := s.config(s.two, second); rec.Code != http.StatusOK {
		t.Fatalf("the second workspace's own token: %d", rec.Code)
	}
	rec = s.config(s.two, first)
	if rec.Code != http.StatusUnauthorized || s.detail(rec) != "scim_token_required" {
		t.Fatalf("the first token on the second workspace: %d %s", rec.Code, rec.Body)
	}
	rec = s.config(s.one, second)
	if rec.Code != http.StatusUnauthorized || s.detail(rec) != "scim_token_required" {
		t.Fatalf("the second token on the first workspace: %d %s", rec.Code, rec.Body)
	}
	if rec := s.config(s.one, first); rec.Code != http.StatusOK {
		t.Fatalf("the first token on its own workspace: %d", rec.Code)
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodDelete, scimTokenPath(s.two), nil); code != http.StatusOK {
		t.Fatal(code)
	}
	if rec := s.config(s.one, first); rec.Code != http.StatusOK {
		t.Fatalf("revoking the second workspace's token ended the first's: %d", rec.Code)
	}
}

func TestASealedRowCopiedToAnotherWorkspaceOpensNothing(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	s.exec(`INSERT INTO scim_tokens (workspace_id, sealed, created_at) SELECT ?, sealed, created_at FROM scim_tokens WHERE workspace_id = ?`, s.two, s.one)
	rec := s.config(s.two, token)
	if rec.Code != http.StatusNotFound || s.detail(rec) != "scim_not_enabled" {
		t.Fatalf("a copied row: %d %s", rec.Code, rec.Body)
	}
}

func TestOnlyTheWorkspacesTokenOpensTheSCIMRoutes(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	access, _ := s.newToken(s.alice.cookie, s.one, "an-access-token")
	cases := map[string][]func(*http.Request){
		"nothing":                nil,
		"a session":              {sameOrigin(s.alice.cookie)},
		"an access token":        {bearer(access)},
		"a session and a token":  {sameOrigin(s.alice.cookie), bearer(access)},
		"a token with no scheme": {func(r *http.Request) { r.Header.Set("Authorization", token) }},
		"a basic scheme":         {func(r *http.Request) { r.Header.Set("Authorization", "Basic "+token) }},
		"an empty bearer":        {func(r *http.Request) { r.Header.Set("Authorization", "Bearer ") }},
		"a near miss":            {bearer(token + "x")},
		"a truncated token":      {bearer(token[:len(token)-1])},
		"two authorization header": {func(r *http.Request) {
			r.Header.Add("Authorization", "Bearer "+token)
			r.Header.Add("Authorization", "Bearer "+token)
		}},
	}
	for name, with := range cases {
		rec := s.request(http.MethodGet, scimConfigPath(s.one), nil, with...)
		if rec.Code != http.StatusUnauthorized || s.detail(rec) != "scim_token_required" || rec.Header().Get("WWW-Authenticate") == "" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if rec := s.request(http.MethodGet, scimConfigPath(s.one), nil, bearer(token), sameOrigin(s.alice.cookie)); rec.Code != http.StatusOK {
		t.Errorf("the right token beside a session: %d", rec.Code)
	}
	for _, path := range []string{"/api/workspaces/%d/members", "/api/workspaces/%d/scim/token"} {
		rec := s.request(http.MethodGet, fmt.Sprintf(path, s.one), nil, bearer(token))
		if rec.Code == http.StatusOK {
			t.Errorf("the SCIM token opened %s", path)
		}
	}
	cfg := decode(s.config(s.one, token))
	if cfg["patch"].(map[string]any)["supported"] != true || cfg["bulk"].(map[string]any)["supported"] != false {
		t.Errorf("the provider's configuration: %v", cfg)
	}
	for _, path := range []string{"/scim/v2/workspaces/x/ServiceProviderConfig", "/scim/v2/", "/scim/v2/workspaces/0/ServiceProviderConfig"} {
		rec := s.request(http.MethodGet, path, nil, bearer(token))
		if rec.Code != http.StatusNotFound || s.detail(rec) != "scim_not_enabled" {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	if rec := s.request(http.MethodGet, fmt.Sprintf("/scim/v2/workspaces/%d/Nothing", s.one), nil, bearer(token)); rec.Code != http.StatusNotFound || s.detail(rec) != "not_found" {
		t.Errorf("an unknown SCIM path: %d %s", rec.Code, rec.Body)
	}
}

func atAddress(addr string) func(*http.Request) {
	return func(r *http.Request) { r.RemoteAddr = addr }
}

func TestTheSCIMSurfaceIsLimitedPerClientAddressBeforeAnyLookup(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	for i := range 600 {
		rec := s.config(s.one, scim.TokenPrefix+"wrong", atAddress("198.51.100.1:1000"))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("request %d: %d", i, rec.Code)
		}
	}
	lookups := s.countStatements("FROM scim_tokens")
	rec := s.config(s.one, token, atAddress("198.51.100.1:1000"))
	if rec.Code != http.StatusTooManyRequests || s.detail(rec) != "scim_rate_limited" || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("over the limit: %d %s", rec.Code, rec.Body)
	}
	if lookups() != 0 {
		t.Fatalf("%d lookups of the token after the limit was reached", lookups())
	}
	if rec := s.config(s.one, token, atAddress("198.51.100.2:1000")); rec.Code != http.StatusOK {
		t.Fatalf("another client: %d", rec.Code)
	}
	if rec := s.config(s.one, token, atAddress("198.51.100.1:2000")); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("the same address from another port: %d", rec.Code)
	}
	s.now = s.now.Add(2 * time.Minute)
	if rec := s.config(s.one, token, atAddress("198.51.100.1:1000")); rec.Code != http.StatusOK {
		t.Fatalf("after the window: %d", rec.Code)
	}
}

func TestTheSCIMSurfaceIsLimitedPerWorkspaceForAuthenticatedCallsOnly(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	other := s.issue(s.alice.cookie, s.two)
	for i := range 1200 {
		addr := fmt.Sprintf("203.0.113.%d:1", i%250+1)
		if i >= 250 {
			addr = fmt.Sprintf("203.0.%d.%d:1", 114+i/250, i%250+1)
		}
		if rec := s.config(s.one, token, atAddress(addr)); rec.Code != http.StatusOK {
			t.Fatalf("request %d: %d %s", i, rec.Code, rec.Body)
		}
	}
	rec := s.config(s.one, token, atAddress("192.0.2.77:1"))
	if rec.Code != http.StatusTooManyRequests || s.detail(rec) != "scim_rate_limited" {
		t.Fatalf("over the workspace's limit: %d %s", rec.Code, rec.Body)
	}
	if rec := s.config(s.one, scim.TokenPrefix+"wrong", atAddress("192.0.2.78:1")); rec.Code != http.StatusUnauthorized {
		t.Fatalf("a wrong token is not counted against the workspace: %d", rec.Code)
	}
	if rec := s.config(s.two, other, atAddress("192.0.2.79:1")); rec.Code != http.StatusOK {
		t.Fatalf("another workspace: %d", rec.Code)
	}
}

func TestTheSCIMSurfaceRefusesALargeBodyBeforeAnyLookup(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	lookups := s.countStatements("FROM scim_tokens")
	for name, presented := range map[string]string{"the right token": token, "a wrong token": scim.TokenPrefix + "y"} {
		big := strings.NewReader(strings.Repeat("a", scim.MaxBody+1))
		r := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/scim/v2/workspaces/%d/Users", s.one), big)
		r.Header.Set("Content-Type", "application/scim+json")
		r.Header.Set("Authorization", "Bearer "+presented)
		rec := httptest.NewRecorder()
		s.h.ServeHTTP(rec, r)
		if rec.Code != http.StatusRequestEntityTooLarge || s.detail(rec) != "scim_too_large" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if lookups() != 0 {
		t.Errorf("%d lookups of the token before the size was refused", lookups())
	}
	small := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/scim/v2/workspaces/%d/Users", s.one), strings.NewReader(`{}`))
	small.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, small)
	if rec.Code != http.StatusNotFound {
		t.Errorf("a small body: %d %s", rec.Code, rec.Body)
	}
}
