package directory_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"golang.org/x/oauth2"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/directory"
	"taskto.ai/taskto/internal/directory/testgoogle"
)

const callback = directory.CallbackPath

var dataCode = regexp.MustCompile(`data-code="([a-z_]+)"`)

func (s *stack) do(cookie *http.Cookie, method, target string, body any, with ...func(*http.Request)) *httptest.ResponseRecorder {
	s.t.Helper()
	var r *http.Request
	if body == nil {
		r = httptest.NewRequest(method, target, nil)
	} else if form, ok := body.(url.Values); ok {
		r = httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		raw, err := json.Marshal(body)
		if err != nil {
			s.t.Fatal(err)
		}
		r = httptest.NewRequest(method, target, bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
	}
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.RemoteAddr = "192.0.2.1:1234"
	if cookie != nil {
		r.AddCookie(cookie)
	}
	for _, f := range with {
		f(r)
	}
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, r)
	return rec
}

func (s *stack) path(workspace int64, rest string) string {
	return fmt.Sprintf("/api/workspaces/%d/directory%s", workspace, rest)
}

func code(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(rec.Body.Bytes(), &body) == nil && body.Code != "" {
		return body.Code
	}
	if m := dataCode.FindStringSubmatch(rec.Body.String()); m != nil {
		return m[1]
	}
	return ""
}

func (s *stack) start(cookie *http.Cookie, workspace int64, current string) *httptest.ResponseRecorder {
	return s.do(cookie, http.MethodPost, s.path(workspace, "/google/start"), map[string]string{
		"client_id": testgoogle.ClientID, "client_secret": testgoogle.ClientSecret, "current": current})
}

type consent struct {
	url    *url.URL
	state  string
	cookie *http.Cookie
}

func (s *stack) begin(cookie *http.Cookie, workspace int64, current string) consent {
	s.t.Helper()
	rec := s.start(cookie, workspace, current)
	if rec.Code != http.StatusOK {
		s.t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	var body directory.Started
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		s.t.Fatal(err)
	}
	u, err := url.Parse(body.URL)
	if err != nil {
		s.t.Fatal(err)
	}
	c := consent{url: u, state: u.Query().Get("state")}
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == "taskto_directory" {
			c.cookie = ck
		}
	}
	if c.state == "" || c.cookie == nil || c.cookie.Value != c.state {
		s.t.Fatalf("no state or cookie: %v %v", c.state, c.cookie)
	}
	return c
}

func (s *stack) returnFromGoogle(method string, cookie *http.Cookie, c consent, code string, with ...func(*http.Request)) *httptest.ResponseRecorder {
	s.t.Helper()
	both := func(r *http.Request) {
		if c.cookie != nil {
			r.AddCookie(c.cookie)
		}
		for _, f := range with {
			f(r)
		}
	}
	if method == http.MethodGet {
		return s.do(cookie, method, callback+"?"+url.Values{"state": {c.state}, "code": {code}}.Encode(), nil, both)
	}
	return s.do(cookie, method, callback, url.Values{"state": {c.state}, "code": {code}}, both)
}

func TestTheConsentIsReadOnlyBoundToTheLoginAndFinishedWithOneButton(t *testing.T) {
	s := newStack(t)
	s.fake.Add(person("14001", "first@example.test"))
	c := s.begin(s.cookie, s.ws, "")

	q := c.url.Query()
	if c.url.Host != "accounts.google.com" || q.Get("scope") != directory.ScopeUsersReadonly || q.Get("access_type") != "offline" ||
		q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("client_id") != testgoogle.ClientID ||
		q.Get("redirect_uri") != "https://taskto.example.test"+callback || q.Get("include_granted_scopes") != "false" {
		t.Fatalf("the consent address: %s", c.url)
	}
	if !c.cookie.HttpOnly || !c.cookie.Secure || c.cookie.SameSite != http.SameSiteLaxMode || c.cookie.Path != callback {
		t.Fatalf("the state cookie: %+v", c.cookie)
	}

	page := s.returnFromGoogle(http.MethodGet, s.cookie, c, testgoogle.AuthCode)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), `<form method="post"`) || len(s.fake.Exchanges()) != 0 {
		t.Fatalf("the page: %d %s", page.Code, page.Body)
	}
	if s.status(s.ws).Connection != directory.StateNotSet || s.events(audit.DirectoryConnected, s.ws) != 0 {
		t.Fatal("a GET connected the workspace")
	}

	done := s.returnFromGoogle(http.MethodPost, s.cookie, c, testgoogle.AuthCode)
	if done.Code != http.StatusOK || !strings.Contains(done.Body.String(), fmt.Sprintf("/w/%d/admin/members", s.ws)) {
		t.Fatalf("the finish: %d %s", done.Code, done.Body)
	}
	exchanges := s.fake.Exchanges()
	if len(exchanges) != 1 || oauth2.S256ChallengeFromVerifier(exchanges[0].Get("code_verifier")) != q.Get("code_challenge") ||
		exchanges[0].Get("redirect_uri") != q.Get("redirect_uri") {
		t.Fatalf("the exchange: %v", exchanges)
	}
	st := s.status(s.ws)
	if st.Connection != directory.StateSet || st.ClientID != testgoogle.ClientID || st.RedirectURI != "https://taskto.example.test"+callback {
		t.Fatalf("%+v", st)
	}
	if s.events(audit.DirectoryConnected, s.ws) != 1 {
		t.Fatal("no connect event")
	}
	s.run()
	if _, ok := s.memberOf(s.ws, "first@example.test"); !ok {
		t.Fatal("the first pull didn't run after connecting")
	}

	replay := s.returnFromGoogle(http.MethodPost, s.cookie, c, testgoogle.AuthCode)
	if replay.Code != http.StatusBadRequest || code(t, replay) != string(apierr.CodeDirectoryConsentState) || s.events(audit.DirectoryConnected, s.ws) != 1 {
		t.Fatalf("a replay: %d %s", replay.Code, replay.Body)
	}

	shown := s.do(s.cookie, http.MethodGet, s.path(s.ws, ""), nil).Body.String()
	for _, plain := range []string{testgoogle.ClientSecret, testgoogle.RefreshToken, testgoogle.AuthCode} {
		if strings.Contains(shown, plain) || strings.Contains(done.Body.String(), plain) || strings.Contains(page.Body.String(), plain) && plain != testgoogle.AuthCode {
			t.Fatalf("a reply shows %q", plain)
		}
	}
	audittest.NoSecrets(t, s.db, map[string]string{"client secret": testgoogle.ClientSecret, "refresh token": testgoogle.RefreshToken, "authorization code": testgoogle.AuthCode})
}

func TestAConsentAttemptIsRefusedFromAnotherBrowserLoginOrPersonAndRecordsNothing(t *testing.T) {
	s := newStack(t)
	c := s.begin(s.cookie, s.ws, "")

	login := s.do(nil, http.MethodPost, "/api/login", map[string]string{"email": "owner@example.test", "password": "fake-owner-password"})
	if login.Code != http.StatusOK || len(login.Result().Cookies()) == 0 {
		t.Fatalf("a second login: %d", login.Code)
	}
	other := login.Result().Cookies()[0]

	wrongCookie := consent{state: c.state, cookie: &http.Cookie{Name: "taskto_directory", Value: "another-state"}}
	cases := map[string]*httptest.ResponseRecorder{
		"another login of the same person":    s.returnFromGoogle(http.MethodPost, other, c, testgoogle.AuthCode),
		"a state cookie that isn't the state": s.returnFromGoogle(http.MethodPost, s.cookie, wrongCookie, testgoogle.AuthCode),
		"no state cookie":                     s.returnFromGoogle(http.MethodPost, s.cookie, consent{state: c.state}, testgoogle.AuthCode),
		"no login":                            s.returnFromGoogle(http.MethodPost, nil, c, testgoogle.AuthCode),
		"a made-up state":                     s.returnFromGoogle(http.MethodPost, s.cookie, consent{state: "x", cookie: &http.Cookie{Name: "taskto_directory", Value: "x"}}, testgoogle.AuthCode),
		"a cross-site form": s.returnFromGoogle(http.MethodPost, s.cookie, c, testgoogle.AuthCode, func(r *http.Request) {
			r.Header.Set("Sec-Fetch-Site", "cross-site")
		}),
	}
	for name, rec := range cases {
		if rec.Code < 400 {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
	if len(s.fake.Exchanges()) != 0 || s.status(s.ws).Connection != directory.StateNotSet || s.events(audit.DirectoryConnected, s.ws) != 0 {
		t.Fatal("a refused attempt left a trace")
	}

	if rec := s.returnFromGoogle(http.MethodPost, s.cookie, c, testgoogle.AuthCode); rec.Code != http.StatusOK {
		t.Fatalf("the real one: %d %s", rec.Code, rec.Body)
	}
}

func TestAProviderRefusalOrABroadScopeConnectsNothingAndRecordsNothing(t *testing.T) {
	s := newStack(t)
	c := s.begin(s.cookie, s.ws, "")
	rec := s.returnFromGoogle(http.MethodPost, s.cookie, c, "a-code-google-refuses")
	if rec.Code != http.StatusBadGateway || code(t, rec) != string(apierr.CodeDirectoryConsentRefused) {
		t.Fatalf("a refused code: %d %s", rec.Code, rec.Body)
	}

	s.fake.GrantScopes(testgoogle.ScopeUsersReadonly + " " + testgoogle.ScopeUsersWrite)
	c = s.begin(s.cookie, s.ws, "")
	rec = s.returnFromGoogle(http.MethodPost, s.cookie, c, testgoogle.AuthCode)
	if rec.Code != http.StatusBadGateway || code(t, rec) != string(apierr.CodeDirectoryConsentRefused) {
		t.Fatalf("a token with a write scope: %d %s", rec.Code, rec.Body)
	}
	if s.status(s.ws).Connection != directory.StateNotSet || s.events(audit.DirectoryConnected, s.ws) != 0 {
		t.Fatal("a refused consent left a trace")
	}
	if n := s.one(`SELECT count(*) FROM scheduled_jobs WHERE kind = ?`, string(directory.Kind)); n != 0 {
		t.Fatal("a refused consent scheduled a pull")
	}
}

func TestTheRoutesAreForAdminsOfThatWorkspaceInASessionOnly(t *testing.T) {
	s := newStack(t)
	other, otherAdmin := s.addWorkspace("admin@other.test")
	invite := s.do(s.cookie, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/invites", s.ws), map[string]string{"email": "member@example.test", "role": "member"})
	var invited struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(invite.Body.Bytes(), &invited)
	joined := s.do(nil, http.MethodPost, "/api/invites/accept", map[string]string{"token": invited.Token, "name": "Member", "password": "fake-member-password"})
	if joined.Code != http.StatusCreated {
		t.Fatalf("a member joining: %d %s", joined.Code, joined.Body)
	}
	member := joined.Result().Cookies()[0]
	minted := s.do(s.cookie, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/tokens", s.ws), map[string]string{"name": "laptop"})
	var token struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(minted.Body.Bytes(), &token)
	if token.Token == "" {
		t.Fatalf("an access token: %d %s", minted.Code, minted.Body)
	}
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token.Token) }

	routes := []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, s.path(s.ws, ""), nil},
		{http.MethodPost, s.path(s.ws, "/google/start"), map[string]string{"client_id": testgoogle.ClientID, "client_secret": testgoogle.ClientSecret, "current": ""}},
		{http.MethodDelete, s.path(s.ws, ""), map[string]string{"current": ""}},
	}
	for _, r := range routes {
		if rec := s.do(member, r.method, r.path, r.body); rec.Code != http.StatusForbidden || code(t, rec) != string(apierr.CodeAdminOnly) {
			t.Errorf("a member on %s %s: %d %s", r.method, r.path, rec.Code, rec.Body)
		}
		if rec := s.do(nil, r.method, r.path, r.body); rec.Code != http.StatusUnauthorized {
			t.Errorf("no login on %s %s: %d", r.method, r.path, rec.Code)
		}
		if rec := s.do(s.cookie, r.method, r.path, r.body, bearer); rec.Code != http.StatusForbidden || code(t, rec) != string(apierr.CodeTokenRefused) {
			t.Errorf("an access token on %s %s: %d %s", r.method, r.path, rec.Code, rec.Body)
		}
	}

	id := s.connect()
	for _, r := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, s.path(s.ws, ""), nil},
		{http.MethodDelete, s.path(s.ws, ""), map[string]string{"current": id}},
		{http.MethodPost, s.path(s.ws, "/google/start"), map[string]string{"client_id": testgoogle.ClientID, "client_secret": testgoogle.ClientSecret, "current": id}},
	} {
		outsider := s.loginAs("admin@other.test", otherAdmin)
		if rec := s.do(outsider, r.method, r.path, r.body); rec.Code != http.StatusNotFound || code(t, rec) != string(apierr.CodeWorkspaceNotFound) {
			t.Errorf("an admin of workspace %d on %s %s: %d %s", other, r.method, r.path, rec.Code, rec.Body)
		}
	}
	if s.status(s.ws).Connection != directory.StateSet || s.events(audit.DirectoryDisconnected, s.ws) != 0 {
		t.Fatal("a refused request changed the connection")
	}
}

func (s *stack) loginAs(email string, user int64) *http.Cookie {
	s.t.Helper()
	hash, err := s.auth.HashSecret(context.Background(), "fake-other-password")
	if err != nil {
		s.t.Fatal(err)
	}
	s.exec(`UPDATE users SET password_hash = ? WHERE id = ?`, hash, user)
	rec := s.do(nil, http.MethodPost, "/api/login", map[string]string{"email": email, "password": "fake-other-password"})
	if rec.Code != http.StatusOK || len(rec.Result().Cookies()) == 0 {
		s.t.Fatalf("login of %s: %d %s", email, rec.Code, rec.Body)
	}
	return rec.Result().Cookies()[0]
}

func TestStartingNeedsTheServersPublicAddressAndAValidClient(t *testing.T) {
	s := newStack(t)
	bad := s.do(s.cookie, http.MethodPost, s.path(s.ws, "/google/start"), map[string]string{"client_id": "nope", "client_secret": testgoogle.ClientSecret, "current": ""})
	if bad.Code != http.StatusBadRequest || code(t, bad) != string(apierr.CodeDirectoryInvalid) {
		t.Fatalf("an invalid client: %d %s", bad.Code, bad.Body)
	}
	if rec := s.start(s.cookie, s.ws, "stale"); rec.Code != http.StatusConflict || code(t, rec) != string(apierr.CodeDirectoryChanged) {
		t.Fatalf("a stale connection: %d %s", rec.Code, rec.Body)
	}
	missing := s.do(s.cookie, http.MethodPost, s.path(s.ws, "/google/start"), map[string]string{"client_id": testgoogle.ClientID})
	if missing.Code != http.StatusBadRequest {
		t.Fatalf("a body with fields missing: %d", missing.Code)
	}
	s.dir.SetPublicURL("http://taskto.example.test")
	if rec := s.start(s.cookie, s.ws, ""); rec.Code != http.StatusConflict || code(t, rec) != string(apierr.CodeDirectoryNeedsPublicURL) {
		t.Fatalf("no https address: %d %s", rec.Code, rec.Body)
	}
	if st := s.status(s.ws); st.RedirectURI != "" {
		t.Fatalf("a redirect address without https: %q", st.RedirectURI)
	}
}

func TestDisconnectingOverTheRouteIsAuditedAndKeepsThePeople(t *testing.T) {
	s := newStack(t)
	s.fake.Add(person("15001", "stays@example.test"))
	id := s.connect()
	s.run()

	if rec := s.do(s.cookie, http.MethodDelete, s.path(s.ws, ""), map[string]string{"current": "stale"}); rec.Code != http.StatusConflict || code(t, rec) != string(apierr.CodeDirectoryChanged) {
		t.Fatalf("a stale disconnect: %d %s", rec.Code, rec.Body)
	}
	rec := s.do(s.cookie, http.MethodDelete, s.path(s.ws, ""), map[string]string{"current": id})
	if rec.Code != http.StatusOK || s.status(s.ws).Connection != directory.StateNotSet || s.events(audit.DirectoryDisconnected, s.ws) != 1 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if _, ok := s.memberOf(s.ws, "stays@example.test"); !ok {
		t.Fatal("disconnecting removed people")
	}
	if n := s.one(`SELECT count(*) FROM scheduled_jobs WHERE kind = ?`, string(directory.Kind)); n != 0 {
		t.Fatal("the pull was left scheduled")
	}
}
