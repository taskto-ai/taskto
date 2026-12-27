package auth

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/audit/audittest"
)

const desktopPath = "/api/desktop/sign-in/"

type desktopApp struct{ verifier, challenge, state string }

func newDesktopApp() desktopApp {
	verifier, _ := newToken()
	state, _ := newToken()
	sum := sha256.Sum256([]byte(verifier))
	return desktopApp{verifier: verifier, challenge: base64.RawURLEncoding.EncodeToString(sum[:]), state: state}
}

func (a desktopApp) request(allow bool) map[string]any {
	return map[string]any{"challenge": a.challenge, "state": a.state, "port": 49152, "allow": allow}
}

type doer interface {
	do(method, path string, body any) *httptest.ResponseRecorder
}

func (a desktopApp) approvedBy(t *testing.T, c doer) string {
	t.Helper()
	rec := c.do(http.MethodPost, desktopPath+"approve", a.request(true))
	expect(t, rec, http.StatusOK)
	to, err := url.Parse(decode[DesktopReturn](t, rec).Redirect)
	if err != nil {
		t.Fatal(err)
	}
	q := to.Query()
	if to.Scheme != "http" || to.Host != "127.0.0.1:49152" || to.Path != "/signin" || len(q) != 2 || q.Get("state") != a.state || q.Get("code") == "" {
		t.Fatalf("return address = %s", to)
	}
	return q.Get("code")
}

func (a desktopApp) proof(code string) map[string]string {
	return map[string]string{"code": code, "verifier": a.verifier}
}

func wantDesktopRefused(t *testing.T, c doer, proof map[string]string) {
	t.Helper()
	for _, step := range []string{"check", "exchange"} {
		rec := c.do(http.MethodPost, desktopPath+step, proof)
		expect(t, rec, http.StatusBadRequest)
		if got := errCode(t, rec); got != "desktop_sign_in_invalid" {
			t.Fatalf("%s refused with %q", step, got)
		}
		if len(rec.Result().Cookies()) != 0 {
			t.Fatalf("a refused %s set a cookie", step)
		}
	}
}

func TestDesktopSignInHandsTheSessionOverOnce(t *testing.T) {
	e := newEnv(t, Options{})
	owner, _ := e.setup()
	ownerID := e.userID(owner)
	app := newDesktopApp()
	code := app.approvedBy(t, owner)
	wantEvent(t, e.one(audit.DesktopSignInApproved), 0, ownerID, audit.TargetUser, ownerID)
	if n := len(e.events(audit.DesktopSignInUsed)); n != 0 {
		t.Fatalf("%d uses recorded before the exchange", n)
	}

	window := e.client()
	for range 2 {
		rec := window.do(http.MethodPost, desktopPath+"check", app.proof(code))
		expect(t, rec, http.StatusOK)
		if got := decode[DesktopAccount](t, rec); got != (DesktopAccount{Name: "Owner", Email: "owner@example.com"}) || window.cookie != nil {
			t.Fatalf("check = %+v, cookie %v", got, window.cookie)
		}
	}
	rec := window.do(http.MethodPost, desktopPath+"exchange", app.proof(code))
	expect(t, rec, http.StatusOK)
	if got := decode[me](t, rec).User.ID; got != ownerID {
		t.Fatalf("signed in as %d, want %d", got, ownerID)
	}
	if window.cookie == nil || window.cookie.Value == owner.cookie.Value {
		t.Fatal("the window has no session of its own")
	}
	expect(t, window.do(http.MethodGet, "/api/me", nil), http.StatusOK)
	expect(t, owner.do(http.MethodGet, "/api/me", nil), http.StatusOK)
	used := e.one(audit.DesktopSignInUsed)
	wantEvent(t, used, 0, ownerID, audit.TargetUser, ownerID)
	if used.Details["method"] != "password" {
		t.Fatalf("details = %v", used.Details)
	}

	wantDesktopRefused(t, e.client(), app.proof(code))
	if n := len(e.events(audit.DesktopSignInUsed)); n != 1 {
		t.Fatalf("a replay left %d uses", n)
	}
}

func TestDesktopCodeWorksOnceUnderARace(t *testing.T) {
	e := newEnv(t, Options{})
	owner, _ := e.setup()
	app := newDesktopApp()
	code := app.approvedBy(t, owner)
	var wg sync.WaitGroup
	statuses := make([]int, 8)
	for i := range statuses {
		c := e.client()
		wg.Go(func() { statuses[i] = c.do(http.MethodPost, desktopPath+"exchange", app.proof(code)).Code })
	}
	wg.Wait()
	won := 0
	for _, status := range statuses {
		if status == http.StatusOK {
			won++
		}
	}
	if won != 1 || e.count(`SELECT count(*) FROM sessions`) != 2 {
		t.Fatalf("statuses = %v", statuses)
	}
}

func TestDesktopCodeRunsOutAfterAMinute(t *testing.T) {
	e := newEnv(t, Options{})
	owner, _ := e.setup()
	app := newDesktopApp()
	code := app.approvedBy(t, owner)
	e.advance(desktopCodeTTL - time.Second)
	expect(t, e.client().do(http.MethodPost, desktopPath+"check", app.proof(code)), http.StatusOK)
	e.advance(time.Second)
	wantDesktopRefused(t, e.client(), app.proof(code))
	if n := len(e.events(audit.DesktopSignInUsed)); n != 0 {
		t.Fatalf("a refused exchange recorded %d uses", n)
	}
	if _, err := SweepEnded(t.Context(), e.db, e.svc.now()); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM desktop_sign_ins`); n != 0 {
		t.Fatalf("%d expired codes kept", n)
	}
}

func TestDesktopCodeNeedsItsOwnVerifier(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	member, joined := e.join(e.invite(owner, ws, "member@example.com", RoleMember), "Member")
	mine, theirs := newDesktopApp(), newDesktopApp()
	ownerCode, memberCode := mine.approvedBy(t, owner), theirs.approvedBy(t, member)

	wantDesktopRefused(t, member, theirs.proof(ownerCode))
	wantDesktopRefused(t, owner, mine.proof(memberCode))
	wantDesktopRefused(t, member, map[string]string{"code": ownerCode, "verifier": mine.challenge})
	wantDesktopRefused(t, member, map[string]string{"code": ownerCode, "verifier": ""})
	wantDesktopRefused(t, member, map[string]string{"code": "", "verifier": mine.verifier})

	rec := e.client().do(http.MethodPost, desktopPath+"exchange", theirs.proof(memberCode))
	expect(t, rec, http.StatusOK)
	if got := decode[me](t, rec).User.ID; got != joined.User.ID {
		t.Fatalf("the member's code signed in user %d", got)
	}
}

func TestDesktopCheckNamesTheAccountAWindowWouldLeave(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	member, _ := e.join(e.invite(owner, ws, "member@example.com", RoleMember), "Member")
	app := newDesktopApp()
	code := app.approvedBy(t, member)
	rec := owner.do(http.MethodPost, desktopPath+"check", app.proof(code))
	expect(t, rec, http.StatusOK)
	if got := decode[DesktopAccount](t, rec); got.Email != "member@example.com" || got.CurrentEmail != "owner@example.com" {
		t.Fatalf("check = %+v", got)
	}
	old := *owner
	expect(t, owner.do(http.MethodPost, desktopPath+"exchange", app.proof(code)), http.StatusOK)
	expect(t, old.do(http.MethodGet, "/api/me", nil), http.StatusUnauthorized)
}

func TestDesktopApprovalTakesOnlyAClosedForm(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	app := newDesktopApp()
	for name, change := range map[string]map[string]any{
		"port 80":           {"port": 80},
		"port 1023":         {"port": 1023},
		"port 65536":        {"port": 65536},
		"negative port":     {"port": -1},
		"port as text":      {"port": "49152@evil.example"},
		"an address":        {"redirect": "https://evil.example"},
		"no challenge":      {"challenge": ""},
		"short challenge":   {"challenge": app.challenge[:42]},
		"padded challenge":  {"challenge": app.challenge + "="},
		"challenge newline": {"challenge": app.challenge + "\n"},
		"no state":          {"state": ""},
		"long state":        {"state": app.state + "AAAA"},
		"no answer":         {"allow": nil},
	} {
		t.Run(name, func(t *testing.T) {
			body := app.request(true)
			for k, v := range change {
				body[k] = v
			}
			expect(t, owner.do(http.MethodPost, desktopPath+"approve", body), http.StatusBadRequest)
		})
	}
	expect(t, e.client().do(http.MethodPost, desktopPath+"approve", app.request(true)), http.StatusUnauthorized)
	token := e.accessToken(owner, ws)
	r := owner.req(http.MethodPost, desktopPath+"approve", app.request(true))
	r.Header.Set("Authorization", "Bearer "+token)
	expect(t, owner.send(r), http.StatusForbidden)
	cross := owner.req(http.MethodPost, desktopPath+"approve", app.request(true))
	cross.Header.Set("Sec-Fetch-Site", "cross-site")
	expect(t, owner.send(cross), http.StatusForbidden)

	rec := owner.do(http.MethodPost, desktopPath+"approve", app.request(false))
	expect(t, rec, http.StatusOK)
	if got, want := decode[DesktopReturn](t, rec).Redirect, "http://127.0.0.1:49152/signin?error=access_denied&state="+app.state; got != want {
		t.Fatalf("a refusal returns to %s, want %s", got, want)
	}
	if n := e.count(`SELECT count(*) FROM desktop_sign_ins`) + len(e.events(audit.DesktopSignInApproved)); n != 0 {
		t.Fatalf("refused approvals left %d rows", n)
	}
}

func TestDesktopCodeEndsWithTheSessionThatMadeIt(t *testing.T) {
	for name, end := range map[string]func(*env, *client, *client, int64, int64){
		"signed out": func(e *env, _, member *client, _, _ int64) {
			expect(e.t, member.do(http.MethodPost, "/api/logout", nil), http.StatusNoContent)
		},
		"disabled": func(e *env, owner, _ *client, ws, id int64) {
			expect(e.t, owner.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/members/%d/disable", ws, id), nil), http.StatusNoContent)
		},
		"password changed": func(e *env, _, member *client, _, _ int64) {
			expect(e.t, member.do(http.MethodPost, "/api/me/password",
				map[string]string{"current_password": otherPassword, "new_password": newPassword}), http.StatusNoContent)
		},
		"a newer approval": func(e *env, _, member *client, _, _ int64) { newDesktopApp().approvedBy(e.t, member) },
		"session policy": func(e *env, _, _ *client, _, _ int64) {
			e.svc.SetSessionPolicy(SessionPolicy{Lifetime: time.Second})
			e.advance(2 * time.Second)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, Options{})
			owner, ws := e.setup()
			member, joined := e.join(e.invite(owner, ws, "member@example.com", RoleMember), "Member")
			app := newDesktopApp()
			code := app.approvedBy(t, member)
			end(e, owner, member, ws, joined.User.ID)
			wantDesktopRefused(t, e.client(), app.proof(code))
		})
	}
}

func TestDesktopSessionLastsNoLongerThanTheOneItCameFrom(t *testing.T) {
	e := newEnv(t, Options{SessionTTL: 10 * time.Hour})
	owner, _ := e.setup()
	e.advance(9 * time.Hour)
	app := newDesktopApp()
	window := e.client()
	expect(t, window.do(http.MethodPost, desktopPath+"exchange", app.proof(app.approvedBy(t, owner))), http.StatusOK)
	e.advance(59 * time.Minute)
	again := newDesktopApp()
	chained := e.client()
	expect(t, chained.do(http.MethodPost, desktopPath+"exchange", again.proof(again.approvedBy(t, window))), http.StatusOK)
	e.advance(time.Minute)
	expect(t, window.do(http.MethodGet, "/api/me", nil), http.StatusUnauthorized)
	expect(t, chained.do(http.MethodGet, "/api/me", nil), http.StatusUnauthorized)
}

func TestDesktopSessionStartsItsOwnIdleTime(t *testing.T) {
	e := newEnv(t, Options{SessionIdleTimeout: time.Hour})
	owner, _ := e.setup()
	for range 3 {
		e.advance(50 * time.Minute)
		expect(t, owner.do(http.MethodGet, "/api/me", nil), http.StatusOK)
	}
	app := newDesktopApp()
	window := e.client()
	expect(t, window.do(http.MethodPost, desktopPath+"exchange", app.proof(app.approvedBy(t, owner))), http.StatusOK)
	expect(t, window.do(http.MethodGet, "/api/me", nil), http.StatusOK)
	e.advance(61 * time.Minute)
	expect(t, window.do(http.MethodGet, "/api/me", nil), http.StatusUnauthorized)
}

func TestDesktopSessionKeepsHowThePersonSignedIn(t *testing.T) {
	s := newSSOEnv(t)
	owner, ws := s.setup()
	provider := s.browser()
	s.wantLogin(provider, s.signIn(provider, "/desktop/sign-in#port=49152", verified("owner@example.com")), "/desktop/sign-in#port=49152", "owner@example.com")
	if _, err := s.db.Exec(`UPDATE workspaces SET require_two_factor = 1 WHERE id = ?`, ws); err != nil {
		t.Fatal(err)
	}
	members := fmt.Sprintf("/api/workspaces/%d/members", ws)
	s.advance(time.Hour)
	for _, c := range []struct {
		from   doer
		method string
		status int
	}{{provider, "sso", http.StatusOK}, {owner, "password", http.StatusForbidden}} {
		app := newDesktopApp()
		window := s.client()
		expect(t, window.do(http.MethodPost, desktopPath+"exchange", app.proof(app.approvedBy(t, c.from))), http.StatusOK)
		expect(t, window.do(http.MethodGet, members, nil), c.status)
		if n := s.count(`SELECT count(*) FROM sessions a JOIN sessions b
			ON b.id <> a.id AND b.login_method = a.login_method AND b.sso_binding = a.sso_binding AND b.created_at = a.created_at AND b.expires_at = a.expires_at
			WHERE a.token_hash = ? AND a.login_method = ? AND (a.sso_binding <> '') = (a.login_method = 'sso')`,
			hashToken(window.cookie.Value), c.method); n != 1 {
			t.Fatalf("the %s session's origin wasn't kept", c.method)
		}
	}
}

func TestDesktopCodeIsKeptOnlyAsAKeyedHash(t *testing.T) {
	e := newEnv(t, Options{})
	owner, _ := e.setup()
	app := newDesktopApp()
	code := app.approvedBy(t, owner)
	plain := sha256.Sum256([]byte(code))
	if n := e.count(`SELECT count(*) FROM desktop_sign_ins WHERE code_mac IN (?, ?)`, []byte(code), plain[:]); n != 0 {
		t.Fatal("the code is stored without the server's key")
	}
	if n := e.count(`SELECT count(*) FROM desktop_sign_ins WHERE code_mac = ?`, e.svc.desktopMAC(code)); n != 1 {
		t.Fatal("the code's keyed hash isn't stored")
	}
	expect(t, e.client().do(http.MethodPost, desktopPath+"exchange", app.proof(code)), http.StatusOK)
	audittest.NoSecrets(t, e.db, map[string]string{"code": code, "verifier": app.verifier, "challenge": app.challenge, "state": app.state})
}

func TestDesktopSignInIsLimited(t *testing.T) {
	e := newEnv(t, Options{})
	owner, _ := e.setup()
	app := newDesktopApp()
	guess := app.proof(strings.Repeat("A", 43))
	c := e.client()
	for range desktopAttempts {
		expect(t, c.do(http.MethodPost, desktopPath+"exchange", guess), http.StatusBadRequest)
	}
	expect(t, c.do(http.MethodPost, desktopPath+"exchange", guess), http.StatusTooManyRequests)
	expect(t, c.do(http.MethodPost, desktopPath+"check", guess), http.StatusTooManyRequests)
	for range desktopAttempts {
		app.approvedBy(t, owner)
	}
	expect(t, owner.do(http.MethodPost, desktopPath+"approve", app.request(true)), http.StatusTooManyRequests)
	e.advance(attemptWindow)
	expect(t, owner.do(http.MethodPost, desktopPath+"approve", app.request(true)), http.StatusOK)
}
