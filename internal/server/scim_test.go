package server

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/backup"
	"taskto.ai/taskto/internal/db"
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
	return newSCIMStackWith(t, []auth.SSOProvider{{ID: "idp", Name: "IdP", Issuer: scimIdP, ClientID: "client", ClientSecret: "secret"}})
}

func newSCIMStackWith(t *testing.T, providers []auth.SSOProvider, more ...func(*Options, *sql.DB)) *scimStack {
	t.Helper()
	ss := &scimStack{now: time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)}
	ss.stack = newStackDB(t, func(o *Options, sqlDB *sql.DB) {
		key, err := serverkey.Load(o.BackupDataDir)
		if err != nil {
			t.Fatal(err)
		}
		o.Auth.Key = key
		o.Auth.SSO = providers
		ready := o.AppsReady
		o.AppsReady = func(a *apps.Service) {
			ready(a)
			if err := a.EnableReminders(o.Scheduler); err != nil {
				t.Fatal(err)
			}
		}
		o.SCIMClock = func() time.Time { return ss.now }
		ss.store = scim.NewStore(sqlDB, key)
		for _, set := range more {
			set(o, sqlDB)
		}
	})
	return ss
}

func scimTokenPath(ws int64) string { return fmt.Sprintf("/api/workspaces/%d/scim/token", ws) }

func scimConfigPath(ws int64) string {
	return fmt.Sprintf("/scim/v2/workspaces/%d/ServiceProviderConfig", ws)
}

func (s *scimStack) currentID(cookie string, ws int64) string {
	s.t.Helper()
	code, body := s.browser(cookie, http.MethodGet, scimTokenPath(ws), nil)
	id, _ := body["id"].(string)
	if code != http.StatusOK || (body["token"] == "set") != (id != "") {
		s.t.Fatalf("status: %d %v", code, body)
	}
	return id
}

func (s *scimStack) post(cookie string, ws int64, current string) (int, map[string]any) {
	s.t.Helper()
	return s.browser(cookie, http.MethodPost, scimTokenPath(ws), map[string]any{"current": current})
}

func (s *scimStack) remove(cookie string, ws int64, current string) (int, map[string]any) {
	s.t.Helper()
	return s.browser(cookie, http.MethodDelete, scimTokenPath(ws), map[string]any{"current": current})
}

func (s *scimStack) issue(cookie string, ws int64) string {
	s.t.Helper()
	code, body := s.post(cookie, ws, s.currentID(cookie, ws))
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
	if code, body := s.browser(s.alice.cookie, http.MethodGet, scimTokenPath(s.one), nil); code != http.StatusOK || fmt.Sprint(body) != "map[id: token:not set]" {
		t.Fatalf("before: %d %v", code, body)
	}
	first := s.issue(s.alice.cookie, s.one)
	if rec := s.config(s.one, first); rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/scim+json" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("first token: %d %v %s", rec.Code, rec.Header(), rec.Body)
	}
	if code, body := s.browser(s.alice.cookie, http.MethodGet, scimTokenPath(s.one), nil); code != http.StatusOK || body["token"] != "set" || len(body["id"].(string)) != 16 {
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

	if code, body := s.remove(s.alice.cookie, s.one, s.currentID(s.alice.cookie, s.one)); code != http.StatusOK || fmt.Sprint(body) != "map[id: token:not set]" {
		t.Fatalf("revoke: %d %v", code, body)
	}
	rec = s.config(s.one, second)
	if rec.Code != http.StatusUnauthorized || s.detail(rec) != "scim_token_required" {
		t.Fatalf("a revoked token: %d %s", rec.Code, rec.Body)
	}
	if code, _ := s.remove(s.alice.cookie, s.one, ""); code != http.StatusOK {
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
	rec := s.request(http.MethodPost, scimTokenPath(s.one), map[string]any{"current": s.currentID(s.alice.cookie, s.one)}, sameOrigin(s.alice.cookie))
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
	before, eventsBefore, id := s.sealed(s.one), s.events(), s.currentID(s.alice.cookie, s.one)
	s.exec(`CREATE TRIGGER audit_refuses BEFORE INSERT ON audit_events WHEN NEW.action LIKE 'scim_%' BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	if code, _ := s.post(s.alice.cookie, s.one, id); code != http.StatusInternalServerError {
		t.Fatalf("rotate: %d", code)
	}
	if code, _ := s.remove(s.alice.cookie, s.one, id); code != http.StatusInternalServerError {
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
			var body any
			if method != http.MethodGet {
				body = map[string]any{"current": ""}
			}
			code, reply := s.browser(tc.cookie, method, scimTokenPath(tc.ws), body)
			if code != tc.code || strings.Contains(fmt.Sprint(reply), token) {
				t.Errorf("%s %s: %d %v", name, method, code, reply)
			}
		}
	}
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
		viaToken := s.request(method, scimTokenPath(s.one), map[string]any{"current": ""}, bearer(access))
		withSession := s.request(method, scimTokenPath(s.one), map[string]any{"current": ""}, sameOrigin(s.alice.cookie), bearer(access))
		for name, rec := range map[string]*httptest.ResponseRecorder{"an access token": viaToken, "an access token beside the session": withSession} {
			if rec.Code != http.StatusForbidden || decode(rec)["code"] != "token_refused" {
				t.Errorf("%s %s: %d %s", name, method, rec.Code, rec.Body)
			}
		}
		viaSCIM := s.request(method, scimTokenPath(s.one), map[string]any{"current": ""}, bearer(token))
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
	if _, err := s.store.Issue(ctx, s.one, s.bob.id, ""); !errors.Is(err, scim.ErrNotAdmin) {
		t.Fatalf("issue by a member: %v", err)
	}
	if err := s.store.Revoke(ctx, s.one, s.bob.id, ""); !errors.Is(err, scim.ErrNotAdmin) {
		t.Fatalf("revoke by a member: %v", err)
	}
	if _, err := s.store.Issue(ctx, s.two, s.bob.id, ""); !errors.Is(err, scim.ErrNotAdmin) {
		t.Fatalf("issue by an outsider: %v", err)
	}
	s.demote(s.alice.id)
	if _, err := s.store.Issue(ctx, s.one, s.alice.id, ""); !errors.Is(err, scim.ErrNotAdmin) {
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
	if rec.Code != http.StatusUnauthorized || s.detail(rec) != "scim_token_required" {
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
	if code, _ := s.remove(s.alice.cookie, s.two, s.currentID(s.alice.cookie, s.two)); code != http.StatusOK {
		t.Fatal(code)
	}
	if rec := s.config(s.one, first); rec.Code != http.StatusOK {
		t.Fatalf("revoking the second workspace's token ended the first's: %d", rec.Code)
	}
}

func TestASealedRowCopiedToAnotherWorkspaceOpensNothing(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	s.exec(`INSERT INTO scim_tokens (workspace_id, token_id, sealed, created_at) SELECT ?, token_id, sealed, created_at FROM scim_tokens WHERE workspace_id = ?`, s.two, s.one)
	rec := s.config(s.two, token)
	if rec.Code != http.StatusUnauthorized || s.detail(rec) != "scim_token_required" {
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
	for feature, supported := range map[string]bool{"patch": true, "filter": true, "bulk": false, "sort": false, "etag": false, "changePassword": false} {
		if cfg[feature].(map[string]any)["supported"] != supported {
			t.Errorf("%s is advertised wrongly: %v", feature, cfg)
		}
	}
	for _, path := range []string{"/scim/v2/workspaces/x/ServiceProviderConfig", "/scim/v2/", "/scim/v2/workspaces/0/ServiceProviderConfig", "/scim/v2/workspaces/999999/ServiceProviderConfig"} {
		rec := s.request(http.MethodGet, path, nil, bearer(token))
		if rec.Code != http.StatusUnauthorized || s.detail(rec) != "scim_token_required" {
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
	if rec.Code != http.StatusBadRequest || s.detail(rec) != "scim_invalid" {
		t.Errorf("a small body: %d %s", rec.Code, rec.Body)
	}
}

func TestAChangeNamesTheTokenTheAdminSawAndIsRefusedWhenItChanged(t *testing.T) {
	s := newSCIMStack(t)
	s.exec(`UPDATE memberships SET role = 'admin' WHERE workspace_id = ? AND user_id = ?`, s.one, s.carol.id)
	refused := func(code int, body map[string]any, what string) {
		t.Helper()
		if code != http.StatusConflict || body["code"] != "scim_token_changed" {
			t.Fatalf("%s: %d %v", what, code, body)
		}
	}

	aliceSaw, carolSaw := s.currentID(s.alice.cookie, s.one), s.currentID(s.carol.cookie, s.one)
	first := s.issue(s.alice.cookie, s.one)
	code, body := s.post(s.carol.cookie, s.one, carolSaw)
	refused(code, body, "a create over a token another admin made")
	if _, leaked := body["value"]; leaked || aliceSaw != carolSaw {
		t.Fatalf("the refusal: %v", body)
	}
	if rec := s.config(s.one, first); rec.Code != http.StatusOK {
		t.Fatalf("the first admin's token after the refused create: %d", rec.Code)
	}

	carolSaw = s.currentID(s.carol.cookie, s.one)
	second := s.issue(s.alice.cookie, s.one)
	code, body = s.post(s.carol.cookie, s.one, carolSaw)
	refused(code, body, "a replace of a token that was replaced")
	code, body = s.remove(s.carol.cookie, s.one, carolSaw)
	refused(code, body, "a revoke of a token that was replaced")
	if rec := s.config(s.one, second); rec.Code != http.StatusOK {
		t.Fatalf("the replacing token after the refused changes: %d", rec.Code)
	}

	carolSaw = s.currentID(s.carol.cookie, s.one)
	if code, _ := s.remove(s.alice.cookie, s.one, carolSaw); code != http.StatusOK {
		t.Fatalf("revoke: %d", code)
	}
	third := s.issue(s.alice.cookie, s.one)
	code, body = s.post(s.carol.cookie, s.one, carolSaw)
	refused(code, body, "a replace naming a token that was revoked and made again")
	code, body = s.remove(s.carol.cookie, s.one, carolSaw)
	refused(code, body, "a revoke naming a token that was revoked and made again")
	if rec := s.config(s.one, third); rec.Code != http.StatusOK {
		t.Fatalf("the newest token after the refused changes: %d", rec.Code)
	}
	code, body = s.post(s.carol.cookie, s.one, "")
	refused(code, body, "a create while a token exists")

	if code, _ := s.remove(s.alice.cookie, s.one, s.currentID(s.alice.cookie, s.one)); code != http.StatusOK {
		t.Fatalf("revoke: %d", code)
	}
	if code, body := s.remove(s.carol.cookie, s.one, carolSaw); code != http.StatusOK || body["token"] != "not set" {
		t.Fatalf("a revoke of what is already gone: %d %v", code, body)
	}
	code, body = s.post(s.carol.cookie, s.one, carolSaw)
	refused(code, body, "a replace of a token that is gone")

	want := []string{"scim_token_created", "scim_token_rotated", "scim_token_revoked", "scim_token_created", "scim_token_revoked"}
	got := s.events()
	if len(got) != len(want) {
		t.Fatalf("audit rows %v", got)
	}
	for i, action := range want {
		if !strings.HasPrefix(got[i], action+":") {
			t.Errorf("audit row %d = %q, want %s", i, got[i], action)
		}
	}
}

func TestAChangeWithNoNamedTokenIsRefusedAndChangesNothing(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	before, eventsBefore := s.sealed(s.one), s.events()
	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		for name, body := range map[string]any{
			"no body":       nil,
			"an empty body": map[string]any{},
			"a null":        map[string]any{"current": nil},
			"a number":      map[string]any{"current": 1},
			"too long":      map[string]any{"current": strings.Repeat("a", 65)},
			"an extra":      map[string]any{"current": "", "force": true},
		} {
			code, reply := s.browser(s.alice.cookie, method, scimTokenPath(s.one), body)
			if code != http.StatusBadRequest || reply["code"] != "invalid_json" {
				t.Errorf("%s %s: %d %v", method, name, code, reply)
			}
		}
	}
	if s.sealed(s.one) != before || fmt.Sprint(s.events()) != fmt.Sprint(eventsBefore) {
		t.Fatal("a refused change was written")
	}
	if rec := s.config(s.one, token); rec.Code != http.StatusOK {
		t.Fatalf("the token after the refused changes: %d", rec.Code)
	}
}

func TestTheTokenAdminRepliesAreNeverCached(t *testing.T) {
	s := newSCIMStack(t)
	id := s.currentID(s.alice.cookie, s.one)
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"a status read": s.request(http.MethodGet, scimTokenPath(s.one), nil, sameOrigin(s.alice.cookie)),
		"a create":      s.request(http.MethodPost, scimTokenPath(s.one), map[string]any{"current": id}, sameOrigin(s.alice.cookie)),
		"a revoke":      s.request(http.MethodDelete, scimTokenPath(s.one), map[string]any{"current": s.currentID(s.alice.cookie, s.one)}, sameOrigin(s.alice.cookie)),
		"a refusal":     s.request(http.MethodPost, scimTokenPath(s.one), map[string]any{"current": "nope"}, sameOrigin(s.alice.cookie)),
		"a non-admin":   s.request(http.MethodGet, scimTokenPath(s.one), nil, sameOrigin(s.bob.cookie)),
	} {
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s: Cache-Control %q", name, got)
		}
	}
}

func TestEveryRefusalOfTheSCIMSurfaceIsTheSameAuthenticationFailure(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	revoked := s.issue(s.alice.cookie, s.two)
	if code, _ := s.remove(s.alice.cookie, s.two, s.currentID(s.alice.cookie, s.two)); code != http.StatusOK {
		t.Fatal(code)
	}
	var want string
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"a workspace with SCIM and a wrong token":    s.config(s.one, token+"x"),
		"a workspace with SCIM and another's token":  s.config(s.one, revoked),
		"a workspace whose token was revoked":        s.config(s.two, revoked),
		"a workspace that never had one":             s.config(s.two, token),
		"a workspace that never existed":             s.config(987654, token),
		"a workspace that isn't a number":            s.request(http.MethodGet, "/scim/v2/workspaces/x/ServiceProviderConfig", nil, bearer(token)),
		"a workspace with SCIM and no token":         s.config(s.one, ""),
		"a workspace that never had one, no token":   s.config(s.two, ""),
		"a workspace that never existed, no token":   s.config(987654, ""),
		"an unknown path of a workspace that is off": s.request(http.MethodGet, fmt.Sprintf("/scim/v2/workspaces/%d/Users", s.two), nil, bearer(token)),
	} {
		if rec.Code != http.StatusUnauthorized || s.detail(rec) != "scim_token_required" || rec.Header().Get("WWW-Authenticate") != `Bearer realm="scim"` {
			t.Errorf("%s: %d %v %s", name, rec.Code, rec.Header(), rec.Body)
		}
		if want == "" {
			want = rec.Body.String()
		}
		if rec.Body.String() != want {
			t.Errorf("%s: a different body: %s", name, rec.Body)
		}
	}
}

func TestTheSCIMBasePathIsNotRedirectedBeforeAuthentication(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	secret := strings.TrimPrefix(token, scim.TokenPrefix)
	for _, base := range []string{
		fmt.Sprintf("/scim/v2/workspaces/%d", s.one),
		fmt.Sprintf("/scim/v2/workspaces/%d", s.two),
		"/scim/v2/workspaces/x",
		"/scim/v2",
	} {
		for _, query := range []string{"", "?access_token=" + token, "?filter=userName+eq+%22a%22"} {
			for name, with := range map[string][]func(*http.Request){"no token": nil, "the token": {bearer(token)}} {
				rec := s.request(http.MethodGet, base+query, nil, with...)
				if rec.Header().Get("Location") != "" || strings.Contains(rec.Body.String(), secret) {
					t.Errorf("%s%s with %s: redirected or repeated the query: %d %v %s", base, query, name, rec.Code, rec.Header(), rec.Body)
				}
				wantCode, wantDetail := http.StatusUnauthorized, "scim_token_required"
				if name == "the token" && base == fmt.Sprintf("/scim/v2/workspaces/%d", s.one) {
					wantCode, wantDetail = http.StatusNotFound, "not_found"
				}
				if rec.Code != wantCode || s.detail(rec) != wantDetail {
					t.Errorf("%s%s with %s: %d %s", base, query, name, rec.Code, rec.Body)
				}
			}
		}
	}
	post := s.request(http.MethodPost, fmt.Sprintf("/scim/v2/workspaces/%d?access_token=%s", s.one, token), map[string]any{"a": 1})
	if post.Code != http.StatusUnauthorized || post.Header().Get("Location") != "" {
		t.Errorf("a POST to the base path: %d %v", post.Code, post.Header())
	}
}

type endlessBody struct{ read int }

func (b *endlessBody) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'a'
	}
	b.read += len(p)
	return len(p), nil
}

func (b *endlessBody) Close() error { return nil }

func TestARequestOfUnknownLengthIsBoundedBeforeAnyLookup(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	lookups := s.countStatements("FROM scim_tokens")
	path := fmt.Sprintf("/scim/v2/workspaces/%d/Users", s.one)
	send := func(body io.ReadCloser, presented string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, path, nil)
		r.Body, r.ContentLength = body, -1
		r.Header.Set("Authorization", "Bearer "+presented)
		rec := httptest.NewRecorder()
		s.h.ServeHTTP(rec, r)
		return rec
	}
	for name, presented := range map[string]string{"the right token": token, "a wrong token": scim.TokenPrefix + "y"} {
		rec := send(io.NopCloser(strings.NewReader(strings.Repeat("a", scim.MaxBody+1))), presented)
		if rec.Code != http.StatusRequestEntityTooLarge || s.detail(rec) != "scim_too_large" {
			t.Errorf("%s, a chunked body over the cap: %d %s", name, rec.Code, rec.Body)
		}
		endless := &endlessBody{}
		rec = send(endless, presented)
		if rec.Code != http.StatusRequestEntityTooLarge || endless.read > scim.MaxBody+64<<10 {
			t.Errorf("%s, a body with no end: %d after %d bytes", name, rec.Code, endless.read)
		}
	}
	if lookups() != 0 {
		t.Errorf("%d lookups of the token before the size was refused", lookups())
	}
	rec := send(io.NopCloser(strings.NewReader(strings.Repeat("a", scim.MaxBody))), token)
	if rec.Code != http.StatusBadRequest || s.detail(rec) != "scim_invalid" {
		t.Errorf("a chunked body at the cap: %d %s", rec.Code, rec.Body)
	}
	if rec := send(io.NopCloser(strings.NewReader(`{}`)), scim.TokenPrefix+"y"); rec.Code != http.StatusUnauthorized {
		t.Errorf("a small chunked body with a wrong token: %d", rec.Code)
	}
	if lookups() != 2 {
		t.Errorf("%d lookups for the two requests that were within the cap", lookups())
	}
}

func TestAnIPv6ClientIsLimitedAsItsWholeSlash64(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	for i := range 600 {
		if rec := s.config(s.one, scim.TokenPrefix+"wrong", atAddress("[2001:db8:0:1::1]:1000")); rec.Code != http.StatusUnauthorized {
			t.Fatalf("request %d: %d", i, rec.Code)
		}
	}
	for name, addr := range map[string]string{"the same address": "[2001:db8:0:1::1]:1", "another in the /64": "[2001:db8:0:1:ffff::2]:1"} {
		if rec := s.config(s.one, token, atAddress(addr)); rec.Code != http.StatusTooManyRequests {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
	if rec := s.config(s.one, token, atAddress("[2001:db8:0:2::1]:1")); rec.Code != http.StatusOK {
		t.Errorf("another /64: %d", rec.Code)
	}
}

func TestAHeaderThatIsNotASCIMTokenIsRefusedBeforeAnyLookup(t *testing.T) {
	s := newSCIMStack(t)
	access, _ := s.newToken(s.alice.cookie, s.one, "an-access-token")
	lookups := s.countStatements("FROM scim_tokens")
	for name, presented := range map[string]string{"an access token": access, "no prefix": "abcdef", "an empty value": ""} {
		rec := s.request(http.MethodGet, scimConfigPath(s.one), nil, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+presented) })
		if rec.Code != http.StatusUnauthorized || s.detail(rec) != "scim_token_required" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if lookups() != 0 {
		t.Errorf("%d lookups of the token for a header that can't be one", lookups())
	}
}

func TestARestoreRefusesTheTokenRevokedAfterTheBackup(t *testing.T) {
	ctx := context.Background()
	s := newSCIMStack(t)
	revoked := s.issue(s.alice.cookie, s.one)
	var archive bytes.Buffer
	if _, err := backup.Create(ctx, s.dir, "v-test", &archive, backup.Options{}); err != nil {
		t.Fatal(err)
	}
	if code, body := s.remove(s.alice.cookie, s.one, s.currentID(s.alice.cookie, s.one)); code != http.StatusOK || body["token"] != "not set" {
		t.Fatalf("revoke: %d %v", code, body)
	}
	kept := s.issue(s.alice.cookie, s.one)
	if rec := s.config(s.one, kept); rec.Code != http.StatusOK {
		t.Fatalf("the token before the restore: %d", rec.Code)
	}

	restored := filepath.Join(t.TempDir(), "restored")
	if _, err := backup.Restore(ctx, bytes.NewReader(archive.Bytes()), restored); err != nil {
		t.Fatal(err)
	}
	restoredDB, err := db.Open(ctx, filepath.Join(restored, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restoredDB.Close() })
	key, err := serverkey.Load(restored)
	if err != nil {
		t.Fatal(err)
	}
	store := scim.NewStore(restoredDB, key)
	mux := http.NewServeMux()
	scim.New(store, scim.Options{}).Routes(mux)

	for name, token := range map[string]string{"the revoked token": revoked, "a token made after the backup": kept} {
		req := httptest.NewRequest(http.MethodGet, scimConfigPath(s.one), nil)
		bearer(token)(req)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized || s.detail(rec) != "scim_token_required" {
			t.Errorf("%s after a restore: %d %s", name, rec.Code, rec.Body)
		}
	}
	if st, err := store.State(ctx, s.one); err != nil || st.Token != scim.StateNotSet || st.ID != "" {
		t.Errorf("the restored workspace's token state: %+v, %v", st, err)
	}
	var revokedEvents int
	if err := restoredDB.QueryRow(`SELECT count(*) FROM audit_events WHERE action = 'scim_token_revoked' AND workspace_id = ?`, s.one).Scan(&revokedEvents); err != nil || revokedEvents == 0 {
		t.Errorf("the restore's audit event: %d, %v", revokedEvents, err)
	}
}

func TestTheSCIMSurfaceRefusesAWorkspaceWhoseDeletionIsRequestedAndWorksAgainAfterTheCancel(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.two)
	if rec := s.config(s.two, token); rec.Code != http.StatusOK {
		t.Fatalf("before the request: %d %s", rec.Code, rec.Body)
	}
	if _, err := s.db.Exec(`INSERT INTO workspace_deletions (workspace_id, workspace_created_at, requested_at, purge_after)
		SELECT id, created_at, '2030-01-01T00:00:00.000Z', '2030-01-31T00:00:00.000Z' FROM workspaces WHERE id = ?`, s.two); err != nil {
		t.Fatal(err)
	}
	rec := s.config(s.two, token)
	if rec.Code != http.StatusForbidden || s.detail(rec) != "workspace_suspended" {
		t.Fatalf("while suspended: %d %s", rec.Code, rec.Body)
	}
	if rec := s.config(s.two, token+"x"); rec.Code != http.StatusUnauthorized || s.detail(rec) != "scim_token_required" {
		t.Fatalf("a wrong token on a suspended workspace says nothing about it: %d %s", rec.Code, rec.Body)
	}
	if _, err := s.db.Exec(`UPDATE workspace_deletions SET state = 'cancelled', cancelled_at = '2030-01-02T00:00:00.000Z' WHERE workspace_id = ?`, s.two); err != nil {
		t.Fatal(err)
	}
	if rec := s.config(s.two, token); rec.Code != http.StatusOK {
		t.Fatalf("after the cancel: %d %s", rec.Code, rec.Body)
	}
}
