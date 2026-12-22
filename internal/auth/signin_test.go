package auth

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/serverkey"
)

type sessionRow struct{ method, binding string }

func (e *env) sessionRows(email string) []sessionRow {
	e.t.Helper()
	rs, err := e.db.Query(`SELECT s.login_method, s.sso_binding FROM sessions s JOIN users u ON u.id = s.user_id WHERE u.email = ? ORDER BY s.id`, email)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = rs.Close() }()
	var out []sessionRow
	for rs.Next() {
		var r sessionRow
		if err := rs.Scan(&r.method, &r.binding); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func (s *ssoEnv) provider() SSOProvider {
	return s.svc.sso.byID["fake"].cfg
}

func (s *ssoEnv) token(b *browser) string {
	s.t.Helper()
	c := b.cookies[s.svc.cookieName()]
	if c == nil {
		s.t.Fatal("no session cookie")
	}
	return c.Value
}

func (s *ssoEnv) uidOf(email string) int64 {
	s.t.Helper()
	var id int64
	var err error
	dbtest.Apart(func() { err = s.db.QueryRow(`SELECT id FROM users WHERE email = ?`, email).Scan(&id) })
	if err != nil {
		s.t.Fatal(err)
	}
	return id
}

func (s *ssoEnv) signInOf(b *browser) SignIn {
	s.t.Helper()
	in, err := s.svc.sessionSignIn(context.Background(), s.db, s.uidOf("owner@example.com"), s.token(b), s.svc.now())
	if err != nil {
		s.t.Fatal(err)
	}
	return in
}

func (s *ssoEnv) providerSession() (*browser, SignIn) {
	s.t.Helper()
	b := s.browser()
	s.wantLogin(b, s.signIn(b, "/", verified("owner@example.com")), "/", "owner@example.com")
	return b, s.signInOf(b)
}

func TestOnlyTheProviderCallbackMakesAProviderSession(t *testing.T) {
	s := newSSOEnv(t)
	s.setup()
	if got := s.sessionRows("owner@example.com"); len(got) != 1 || got[0] != (sessionRow{"password", ""}) {
		t.Fatalf("the setup session is %v", got)
	}
	if rec := s.client().login("owner@example.com", ownerPassword); rec.Code != http.StatusOK {
		t.Fatal(rec.Body.String())
	}
	b, in := s.providerSession()
	want := s.svc.SignInBinding(s.provider(), "sub-1", testPublicURL)
	if !in.Provider() || in.Binding != want || want == "" {
		t.Fatalf("the provider session is %+v, want binding %q", in, want)
	}
	rows := s.sessionRows("owner@example.com")
	if len(rows) != 3 || rows[0].method != "password" || rows[1].method != "password" || rows[2].method != "sso" {
		t.Fatalf("sessions: %v", rows)
	}
	if strings.Contains(b.cookies[s.svc.cookieName()].Value, in.Binding) {
		t.Fatal("the cookie carries the binding")
	}
}

func TestASessionOfTheOldShapeIsAPasswordSession(t *testing.T) {
	e := newEnv(t, Options{})
	owner, _ := e.setup()
	_ = owner
	if _, err := e.db.Exec(`INSERT INTO sessions (public_id, token_hash, user_id, created_at, expires_at) VALUES ('legacy', 'abc', 1, ?, ?)`,
		stamp(e.now), stamp(e.now.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	in, err := e.svc.sessionSignIn(context.Background(), e.db, 1, "", e.now)
	if err == nil {
		t.Fatalf("an empty token reads a session: %+v", in)
	}
	var method, binding string
	if err := e.db.QueryRow(`SELECT login_method, sso_binding FROM sessions WHERE public_id = 'legacy'`).Scan(&method, &binding); err != nil {
		t.Fatal(err)
	}
	if (SignIn{Method: method, Binding: binding}).Provider() || method != "password" {
		t.Fatalf("%q %q", method, binding)
	}
	if (SignIn{Method: "sso"}).Provider() {
		t.Fatal("a provider session with no binding counts")
	}
}

func TestTheCallbackShowsNoSubjectSecretOrBindingAnywhere(t *testing.T) {
	logs := captureLogs(t)
	s := newSSOEnv(t)
	s.setup()
	b := s.browser()
	ok := s.signIn(b, "/", verified("owner@example.com"))
	s.wantLogin(b, ok, "/", "owner@example.com")
	stranger := verified("stranger@example.com")
	stranger["sub"] = "sub-stranger"
	refused := s.signIn(s.browser(), "", stranger)
	s.wantFailure(refused, apierr.CodeSSONoAccount)
	binding := s.svc.SignInBinding(s.provider(), "sub-1", testPublicURL)
	if binding == "" {
		t.Fatal("no binding")
	}
	var audits []string
	rows, err := s.db.Query(`SELECT action || ' ' || target_type || ' ' || details FROM audit_events`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var row string
		if err := rows.Scan(&row); err != nil {
			t.Fatal(err)
		}
		audits = append(audits, row)
	}
	reply := func(rec *httptest.ResponseRecorder) string {
		return rec.Body.String() + fmt.Sprint(rec.Header())
	}
	seen := map[string]string{
		"the reply":         reply(ok),
		"the refused reply": reply(refused),
		"the logs":          logs.String(),
		"the audit":         strings.Join(audits, "\n"),
	}
	for where, text := range seen {
		for what, canary := range map[string]string{"subject": "sub-1", "refused subject": "sub-stranger", "secret": testClientSecret, "binding": binding} {
			if strings.Contains(text, canary) {
				t.Errorf("the %s is in %s", what, where)
			}
		}
	}
}

func TestTheBindingCoversTheWholeProviderConfigurationAndIsUnambiguous(t *testing.T) {
	e := newEnv(t, Options{})
	base := SSOProvider{ID: "p", Name: "P", Issuer: "https://idp.example/tenant", ClientID: "app", ClientSecret: "secret",
		Scopes: []string{"openid", "email"}, Screen: true}
	origin := "https://taskto.example.com"
	ref := e.svc.SignInBinding(base, "sub", origin)
	if ref == "" || strings.Contains(ref, "secret") {
		t.Fatalf("%q", ref)
	}
	vary := map[string]func(p *SSOProvider) (string, string){
		"id":      func(p *SSOProvider) (string, string) { p.ID = "q"; return "sub", origin },
		"issuer":  func(p *SSOProvider) (string, string) { p.Issuer = "https://idp.example/tenant2"; return "sub", origin },
		"subject": func(p *SSOProvider) (string, string) { return "other", origin },
		"client":  func(p *SSOProvider) (string, string) { p.ClientID = "app2"; return "sub", origin },
		"secret":  func(p *SSOProvider) (string, string) { p.ClientSecret = "secret2"; return "sub", origin },
		"origin":  func(p *SSOProvider) (string, string) { return "sub", "https://other.example.com" },
		"scopes": func(p *SSOProvider) (string, string) {
			p.Scopes = []string{"openid", "email", "forbidden_scope"}
			return "sub", origin
		},
		"trust":    func(p *SSOProvider) (string, string) { p.TrustEmail = true; return "sub", origin },
		"source":   func(p *SSOProvider) (string, string) { p.Screen = false; return "sub", origin },
		"no scope": func(p *SSOProvider) (string, string) { p.Scopes = []string{"openid"}; return "sub", origin },
	}
	for name, f := range vary {
		p := base
		p.Scopes = slices.Clone(base.Scopes)
		subject, o := f(&p)
		if got := e.svc.SignInBinding(p, subject, o); got == ref {
			t.Errorf("changing the %s keeps the binding", name)
		}
	}
	collide := func(a, b SSOProvider, as, bs string) {
		t.Helper()
		if e.svc.SignInBinding(a, as, origin) == e.svc.SignInBinding(b, bs, origin) {
			t.Errorf("%+v/%s and %+v/%s share a binding", a, as, b, bs)
		}
	}
	x, y := base, base
	x.ClientID, x.ClientSecret = "app|v2", "secret"
	y.ClientID, y.ClientSecret = "app", "v2|secret"
	collide(x, y, "sub", "sub")
	x, y = base, base
	x.Issuer, x.ClientID = "https://idp.example/tenant", "-app"
	y.Issuer, y.ClientID = "https://idp.example/tenant-", "app"
	collide(x, y, "sub", "sub")
	x, y = base, base
	x.Scopes, y.Scopes = []string{"openid", "a,b", "c"}, []string{"openid", "a", "b,c"}
	collide(x, y, "sub", "sub")
	collide(base, base, "ab", "a")

	perm := base
	perm.Scopes = []string{"email", "openid", "email"}
	if e.svc.SignInBinding(perm, "sub", origin) != ref {
		t.Error("the order or repetition of the scopes changes the binding")
	}
	if !slices.Equal(perm.Scopes, []string{"email", "openid", "email"}) {
		t.Errorf("the scopes were changed: %v", perm.Scopes)
	}
	if (&Service{}).SignInBinding(base, "sub", origin) != "" {
		t.Error("a server with no key makes a binding")
	}
}

func TestTheSameProviderUnderAnotherServerKeyHasAnotherBinding(t *testing.T) {
	e := newEnv(t, Options{})
	p := SSOProvider{ID: "p", Name: "P", Issuer: "https://idp.example/tenant", ClientID: "app", ClientSecret: "secret",
		Scopes: []string{"openid", "email"}}
	first := e.svc.SignInBinding(p, "sub", "https://taskto.example.com")
	other, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e.svc.key = other
	if second := e.svc.SignInBinding(p, "sub", "https://taskto.example.com"); first == "" || second == first {
		t.Fatalf("the binding does not depend on the server key: %q %q", first, second)
	}
}

func TestASignInSurvivesOnlyWhileTheConfigurationThatMadeItDoes(t *testing.T) {
	s := newSSOEnv(t)
	s.setup()
	_, in := s.providerSession()
	uid := s.uidOf("owner@example.com")
	ctx := context.Background()
	p := s.provider()
	survives := func(providers []SSOProvider, origin string) bool {
		t.Helper()
		ok, err := s.svc.SignInSurvives(ctx, s.db, uid, in, providers, origin)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !survives([]SSOProvider{p}, testPublicURL) {
		t.Fatal("the unchanged configuration doesn't count")
	}
	other := p
	other.ID = "unrelated"
	other.Issuer = "https://elsewhere.example"
	if !survives([]SSOProvider{other, p}, testPublicURL) {
		t.Fatal("an unrelated provider next to it hides it")
	}
	for name, f := range map[string]func(*SSOProvider){
		"secret": func(p *SSOProvider) { p.ClientSecret = "a-new-secret" },
		"client": func(p *SSOProvider) { p.ClientID = "another-client" },
		"scopes": func(p *SSOProvider) { p.Scopes = append(slices.Clone(p.Scopes), "forbidden_scope") },
		"trust":  func(p *SSOProvider) { p.TrustEmail = true },
		"source": func(p *SSOProvider) { p.Screen = true },
		"id":     func(p *SSOProvider) { p.ID = "renamed" },
	} {
		changed := p
		f(&changed)
		if survives([]SSOProvider{changed}, testPublicURL) {
			t.Errorf("a changed %s still counts", name)
		}
	}
	if survives([]SSOProvider{p}, "https://another.example.com") {
		t.Error("another callback origin still counts")
	}
	if survives([]SSOProvider{p}, "") || survives(nil, testPublicURL) {
		t.Error("no provider or no origin counts")
	}
	if ok, err := s.svc.SignInSurvives(ctx, s.db, uid, SignIn{Method: "password"}, []SSOProvider{p}, testPublicURL); err != nil || ok {
		t.Errorf("a password session counts: %v %v", ok, err)
	}
	if ok, err := s.svc.SignInSurvives(ctx, s.db, uid+1, in, []SSOProvider{p}, testPublicURL); err != nil || ok {
		t.Errorf("another person's identity counts: %v %v", ok, err)
	}
	s.run(`UPDATE user_identities SET subject = 'sub-2' WHERE user_id = ?`, uid)
	if survives([]SSOProvider{p}, testPublicURL) {
		t.Error("an identity linked to another subject still counts")
	}
	s.run(`DELETE FROM user_identities WHERE user_id = ?`, uid)
	if survives([]SSOProvider{p}, testPublicURL) {
		t.Error("no linked identity still counts")
	}
}

func TestASubjectLinkedAtAnotherIssuerAndAnEmptyOriginNeverCount(t *testing.T) {
	s := newSSOEnv(t)
	s.setup()
	_, in := s.providerSession()
	uid := s.uidOf("owner@example.com")
	ctx := context.Background()
	p := s.provider()
	s.run(`UPDATE user_identities SET issuer = ? WHERE user_id = ?`, "https://elsewhere.example", uid)
	if ok, err := s.svc.SignInSurvives(ctx, s.db, uid, in, []SSOProvider{p}, testPublicURL); err != nil || ok {
		t.Fatalf("the same subject linked at another issuer counts: %v %v", ok, err)
	}
	s.run(`UPDATE user_identities SET issuer = ? WHERE user_id = ?`, p.Issuer, uid)
	emptyOrigin := SignIn{Method: in.Method, Binding: s.svc.SignInBinding(p, "sub-1", "")}
	if ok, err := s.svc.SignInSurvives(ctx, s.db, uid, emptyOrigin, []SSOProvider{p}, ""); err != nil || ok {
		t.Fatalf("a binding made over no origin counts: %v %v", ok, err)
	}
}

func (e *env) run(q string, args ...any) {
	e.t.Helper()
	if _, err := e.db.Exec(q, args...); err != nil {
		e.t.Fatal(err)
	}
}

func TestTheRunningIssuersAreTheOnesTheFileNames(t *testing.T) {
	s := newSSOEnv(t)
	if got := s.svc.RunningIssuers(); len(got) != 1 || got[0] != s.idp.srv.URL {
		t.Fatalf("%v", got)
	}
}

type reauthEnv struct {
	*ssoEnv
	acted int
	h     http.Handler
}

func newReauthEnv(t *testing.T) *reauthEnv {
	t.Helper()
	r := &reauthEnv{ssoEnv: newSSOEnv(t)}
	mux := http.NewServeMux()
	handler := func(orSignIn bool) http.Handler {
		return r.svc.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			var body struct{ Password, Code string }
			_ = json.NewDecoder(req.Body).Decode(&body)
			act := func(ctx context.Context, tx *sql.Tx, _ int64) error {
				r.acted++
				_, err := tx.ExecContext(ctx, `INSERT INTO audit_marker (n) VALUES (1)`)
				return err
			}
			var done bool
			var err error
			if orSignIn {
				done, err = r.svc.ReauthenticateOrSignIn(w, req, body.Password, body.Code, act)
			} else {
				done, err = r.svc.Reauthenticate(w, req, body.Password, body.Code, act)
			}
			if err != nil {
				http.Error(w, "act failed", http.StatusInternalServerError)
				return
			}
			if done {
				w.WriteHeader(http.StatusNoContent)
			}
		}))
	}
	mux.Handle("POST /t/sign-in", handler(true))
	mux.Handle("POST /t/plain", handler(false))
	r.h = r.svc.ClientAddr(CSRF(mux))
	r.run(`CREATE TABLE audit_marker (n INTEGER)`)
	return r
}

func (r *reauthEnv) post(path, token string, body map[string]string, bearer string) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.RemoteAddr = "192.0.2.1:1234"
	if token != "" {
		req.Header.Add("Cookie", r.svc.cookieName()+"="+token)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	return rec
}

func (r *reauthEnv) marks() int { return r.count(`SELECT count(*) FROM audit_marker`) }

func (r *reauthEnv) passwordless() (*browser, string) {
	r.setup()
	r.run(`UPDATE users SET password_hash = ''`)
	b, _ := r.providerSession()
	return b, r.token(b)
}

func (r *reauthEnv) setAge(token string, age time.Duration) {
	r.run(`UPDATE sessions SET created_at = ? WHERE token_hash = ?`, stamp(r.svc.now().Add(-age)), hashToken(token))
}

func wantCode(t *testing.T, rec *httptest.ResponseRecorder, status int, code apierr.Code) {
	t.Helper()
	var got struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if rec.Code != status || got.Code != string(code) {
		t.Fatalf("%d %s, want %d %s", rec.Code, rec.Body.String(), status, code)
	}
}

func TestAnAccountWithNoPasswordConfirmsWithAFreshProviderSignInAlone(t *testing.T) {
	r := newReauthEnv(t)
	_, token := r.passwordless()
	if rec := r.post("/t/sign-in", token, nil, ""); rec.Code != http.StatusNoContent || r.acted != 1 || r.marks() != 1 {
		t.Fatalf("%d %s, acted %d", rec.Code, rec.Body.String(), r.acted)
	}
	wantCode(t, r.post("/t/plain", token, nil, ""), http.StatusForbidden, apierr.CodeReauthUnavailable)
	if r.acted != 1 || r.marks() != 1 {
		t.Fatal("a caller that doesn't take a provider sign-in acted")
	}
}

func TestTheFreshnessOfAProviderSignInHasBothBounds(t *testing.T) {
	r := newReauthEnv(t)
	_, token := r.passwordless()
	for name, tt := range map[string]struct {
		age time.Duration
		ok  bool
	}{
		"just made":           {0, true},
		"four fifty-nine":     {5*time.Minute - time.Millisecond, true},
		"exactly five":        {5 * time.Minute, true},
		"one unit past":       {5*time.Minute + time.Millisecond, false},
		"six minutes":         {6 * time.Minute, false},
		"in the future":       {-time.Millisecond, false},
		"a day in the future": {-24 * time.Hour, false},
	} {
		r.setAge(token, tt.age)
		before := r.acted
		rec := r.post("/t/sign-in", token, nil, "")
		if tt.ok && (rec.Code != http.StatusNoContent || r.acted != before+1) {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
		if !tt.ok {
			if rec.Code != http.StatusForbidden || r.acted != before {
				t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
			}
			wantCode(t, rec, http.StatusForbidden, apierr.CodeReauthSignInRequired)
		}
	}
}

func TestASessionThatExpiresBeforeTheTransactionReadsItNeverCounts(t *testing.T) {
	r := newReauthEnv(t)
	_, token := r.passwordless()
	uid := r.uidOf("owner@example.com")
	read := func() error {
		return r.svc.write(context.Background(), func(tx *sql.Tx) error {
			return r.svc.freshProviderSignIn(context.Background(), tx, uid, token)
		})
	}
	if err := read(); err != nil {
		t.Fatalf("before the expiry: %v", err)
	}
	r.run(`UPDATE sessions SET expires_at = ? WHERE token_hash = ?`, stamp(r.now.Add(-time.Second)), hashToken(token))
	if err := read(); !errors.Is(err, errSessionGone) {
		t.Fatalf("a session past its expiry counts: %v", err)
	}
}

func TestOnlyAFreshSessionOfTheSameCookieCounts(t *testing.T) {
	r := newReauthEnv(t)
	_, stale := r.passwordless()
	r.setAge(stale, 10*time.Minute)
	b2 := r.browser()
	r.wantLogin(b2, r.signIn(b2, "/", verified("owner@example.com")), "/", "owner@example.com")
	fresh := r.token(b2)
	wantCode(t, r.post("/t/sign-in", stale, nil, ""), http.StatusForbidden, apierr.CodeReauthSignInRequired)
	if r.post("/t/sign-in", fresh, nil, "").Code != http.StatusNoContent || r.acted != 1 {
		t.Fatal("the fresh cookie is refused")
	}
}

func TestAPasswordOrOldSessionOfAnAccountWithNoPasswordNeverCounts(t *testing.T) {
	r := newReauthEnv(t)
	owner, _ := r.setup()
	b, _ := r.providerSession()
	_ = b
	r.run(`UPDATE users SET password_hash = ''`)
	oldToken := owner.cookie.Value
	wantCode(t, r.post("/t/sign-in", oldToken, nil, ""), http.StatusForbidden, apierr.CodeReauthSignInRequired)
	r.run(`UPDATE sessions SET login_method = 'password' WHERE token_hash = ?`, hashToken(r.token(b)))
	wantCode(t, r.post("/t/sign-in", r.token(b), nil, ""), http.StatusForbidden, apierr.CodeReauthSignInRequired)
	r.run(`UPDATE sessions SET login_method = 'sso', sso_binding = '' WHERE token_hash = ?`, hashToken(r.token(b)))
	wantCode(t, r.post("/t/sign-in", r.token(b), nil, ""), http.StatusForbidden, apierr.CodeReauthSignInRequired)
	if r.acted != 0 || r.marks() != 0 {
		t.Fatal("a refused request acted")
	}
}

func TestAnAccessTokenIsRefusedBesideAFreshCookie(t *testing.T) {
	r := newReauthEnv(t)
	owner, ws := r.setup()
	tok := r.accessToken(owner, ws)
	r.run(`UPDATE users SET password_hash = ''`)
	b, _ := r.providerSession()
	rec := r.post("/t/sign-in", r.token(b), nil, tok)
	if rec.Code != http.StatusForbidden && rec.Code != http.StatusUnauthorized {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if r.acted != 0 || r.marks() != 0 {
		t.Fatal("acted")
	}
}

func TestTheConfirmationItselfRefusesAnAccessToken(t *testing.T) {
	r := newReauthEnv(t)
	owner, ws := r.setup()
	tok := r.accessToken(owner, ws)
	r.run(`UPDATE users SET password_hash = ''`)
	b, _ := r.providerSession()
	acted := false
	for _, orSignIn := range []bool{true, false} {
		req := httptest.NewRequest(http.MethodPost, "/t/sign-in", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Add("Cookie", r.svc.cookieName()+"="+r.token(b))
		u, err := r.svc.sessionUser(req.Context(), r.token(b))
		if err != nil {
			t.Fatal(err)
		}
		req = req.WithContext(context.WithValue(req.Context(), userKey{}, u))
		act := func(context.Context, *sql.Tx, int64) error { acted = true; return nil }
		rec := httptest.NewRecorder()
		var done bool
		if orSignIn {
			done, err = r.svc.ReauthenticateOrSignIn(rec, req, "", "", act)
		} else {
			done, err = r.svc.Reauthenticate(rec, req, "", "", act)
		}
		if err != nil || done || acted {
			t.Fatalf("orSignIn=%v: done=%v acted=%v err=%v", orSignIn, done, acted, err)
		}
		wantCode(t, rec, http.StatusForbidden, apierr.CodeTokenRefused)
	}
}

func TestAPasswordSetAfterTheFirstReadIsNotAProviderOnlyAccountAnyMore(t *testing.T) {
	r := newReauthEnv(t)
	_, token := r.passwordless()
	err := r.svc.write(context.Background(), func(tx *sql.Tx) error {
		if err := r.svc.freshProviderSignIn(context.Background(), tx, r.uidOf("owner@example.com"), token); err != nil {
			t.Fatalf("before: %v", err)
		}
		if _, err := tx.Exec(`UPDATE users SET password_hash = 'x'`); err != nil {
			return err
		}
		return r.svc.freshProviderSignIn(context.Background(), tx, r.uidOf("owner@example.com"), token)
	})
	if !errors.Is(err, errPasswordChanged) {
		t.Fatalf("%v", err)
	}
}

func TestAnAccountWithTwoFactorOnStillGivesACodeAfterAProviderSignIn(t *testing.T) {
	r := newReauthEnv(t)
	owner, _ := r.setup()
	two := r.turnOn(owner, ownerPassword)
	r.run(`UPDATE users SET password_hash = ''`)
	b, _ := r.providerSession()
	token := r.token(b)
	rec := r.post("/t/sign-in", token, nil, "")
	if rec.Code == http.StatusNoContent || r.acted != 0 || r.marks() != 0 {
		t.Fatalf("no code: %d %s", rec.Code, rec.Body.String())
	}
	wantCode(t, r.post("/t/sign-in", token, map[string]string{"code": "000000"}, ""), http.StatusForbidden, apierr.CodeWrongTwoFactorCode)
	if rec := r.post("/t/sign-in", token, map[string]string{"code": r.codeNow(two.secret)}, ""); rec.Code != http.StatusNoContent || r.acted != 1 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}

func TestARefusedProviderConfirmationLeavesTheSecondFactorAlone(t *testing.T) {
	r := newReauthEnv(t)
	owner, _ := r.setup()
	two := r.turnOn(owner, ownerPassword)
	r.run(`UPDATE users SET password_hash = ''`)
	b, _ := r.providerSession()
	token := r.token(b)
	r.setAge(token, 20*time.Minute)
	before := r.count(`SELECT count(*) FROM user_totp WHERE last_step > 0`)
	wantCode(t, r.post("/t/sign-in", token, map[string]string{"code": r.codeNow(two.secret)}, ""), http.StatusForbidden, apierr.CodeReauthSignInRequired)
	if after := r.count(`SELECT count(*) FROM user_totp WHERE last_step > 0`); after != before || r.acted != 0 {
		t.Fatalf("the code was spent by a refused request: %d -> %d", before, after)
	}
}
