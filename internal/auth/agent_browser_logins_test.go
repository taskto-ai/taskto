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
	agentchrome "taskto.ai/taskto/internal/browser"
)

func browserHash(t *testing.T, c *client) string {
	t.Helper()
	login, ok := agentchrome.LoginOf(c.cookie.Name, c.cookie.Value)
	if !ok {
		t.Fatalf("a browser doesn't report the cookie %q", c.cookie.Name)
	}
	return login
}

func (e *env) endInBrowser(actor int64, found ...*client) {
	e.t.Helper()
	hashes := make([]string, len(found))
	for i, c := range found {
		hashes[i] = browserHash(e.t, c)
	}
	if n, err := e.svc.EndAgentBrowserLogins(e.t.Context(), actor, hashes); err != nil || n != len(found) {
		e.t.Fatalf("%d logins ended, %v; want %d", n, err, len(found))
	}
}

func (e *env) desktopLoginBy(c *client) *client {
	e.t.Helper()
	app := newDesktopApp()
	window := e.client()
	expect(e.t, window.do(http.MethodPost, desktopPath+"exchange", app.proof(app.approvedBy(e.t, c))), http.StatusOK)
	return window
}

func (e *env) wantLogin(what string, c *client, status int) {
	e.t.Helper()
	if rec := c.do(http.MethodGet, "/api/me", nil); rec.Code != status {
		e.t.Errorf("%s: %d, want %d", what, rec.Code, status)
	}
}

func (e *env) wantToken(what, token string, live bool) {
	e.t.Helper()
	got := e.withToken(token, http.MethodGet, "/api/workspaces/1/members", nil)
	if (got != http.StatusUnauthorized) != live {
		e.t.Errorf("%s: %d, want it accepted: %v", what, got, live)
	}
}

func wantMade(t *testing.T, ev audit.Row, desktop, tokens int) {
	t.Helper()
	if len(ev.Details) != 2 || ev.Details["desktop_logins_ended"] != float64(desktop) || ev.Details["access_ended"] != float64(tokens) {
		t.Errorf("details = %v, want %d desktop logins and %d tokens and nothing else", ev.Details, desktop, tokens)
	}
}

func TestEndingTheAgentBrowsersLoginsIsExactAndAudited(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	alice, _ := e.join(e.invite(owner, ws, "alice@example.com", RoleMember), "Alice")
	inBrowser := e.loginAs("owner@example.com", ownerPassword, safariIOS)
	ownerID, aliceID := e.userID(owner), e.userID(alice)
	end := func(hashes ...string) int {
		t.Helper()
		n, err := e.svc.EndAgentBrowserLogins(t.Context(), ownerID, hashes)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}

	if n := end() + end(strings.Repeat("0", 64)); n != 0 || len(e.events(audit.AgentBrowserLoginEnded)) != 0 {
		t.Fatalf("%d logins ended for no match, %d events", n, len(e.events(audit.AgentBrowserLoginEnded)))
	}
	ctx, stop := e.svc.WatchSession(inBrowser.req(http.MethodGet, "/api/me", nil), time.Hour)
	defer stop()
	if n := end(strings.Repeat("0", 64), browserHash(t, inBrowser)); n != 1 {
		t.Fatalf("%d logins ended, want 1", n)
	}
	if ctx.Err() == nil {
		t.Error("the login's live connection is still open")
	}
	expect(t, inBrowser.do(http.MethodGet, "/api/me", nil), http.StatusUnauthorized)
	expect(t, owner.do(http.MethodGet, "/api/me", nil), http.StatusOK)
	expect(t, alice.do(http.MethodGet, "/api/me", nil), http.StatusOK)
	ev := e.one(audit.AgentBrowserLoginEnded)
	wantID(t, "actor", ev.ActorID, ownerID)
	wantID(t, "target", ev.TargetID, ownerID)
	wantMade(t, ev, 0, 0)

	if n := end(browserHash(t, alice)); n != 1 {
		t.Fatalf("another account's login in the browser: %d ended, want 1", n)
	}
	expect(t, alice.do(http.MethodGet, "/api/me", nil), http.StatusUnauthorized)
	ev = e.events(audit.AgentBrowserLoginEnded)[1]
	wantID(t, "actor", ev.ActorID, ownerID)
	wantID(t, "target", ev.TargetID, aliceID)
}

func TestWhatALoginInTheAgentsBrowserMadeEndsWithIt(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	alice, _ := e.join(e.invite(owner, ws, "alice@example.com", RoleMember), "Alice")
	ownerID := e.userID(owner)
	other := e.addWorkspace(ownerID, "Other")
	inBrowser := e.loginAs("owner@example.com", ownerPassword, safariIOS)
	keptWindow, keptToken, aliceToken := e.desktopLoginBy(owner), e.accessToken(owner, ws), e.accessToken(alice, ws)

	window := e.desktopLoginBy(inBrowser)
	second := e.desktopLoginBy(window)
	made := map[string]string{
		"a token":                              e.accessToken(inBrowser, ws),
		"a token of another workspace":         e.accessToken(inBrowser, other),
		"a desktop login's token":              e.accessToken(window, ws),
		"a second desktop login's token":       e.accessToken(second, ws),
		"a connected assistant's pasted token": e.assistantToken(inBrowser, ws),
	}
	for what, token := range made {
		e.wantToken(what+" before", token, true)
	}
	pending := newDesktopApp()
	code, throughWindow := pending.approvedBy(t, inBrowser), newDesktopApp()
	windowCode := throughWindow.approvedBy(t, window)
	live, stop := e.svc.WatchSession(second.req(http.MethodGet, "/api/me", nil), time.Hour)
	defer stop()

	e.endInBrowser(ownerID, inBrowser)

	if live.Err() == nil {
		t.Error("the live connection of a desktop login made there is still open")
	}
	e.wantLogin("the login", inBrowser, http.StatusUnauthorized)
	e.wantLogin("the desktop login", window, http.StatusUnauthorized)
	e.wantLogin("the desktop login made by it", second, http.StatusUnauthorized)
	for what, token := range made {
		e.wantToken(what, token, false)
	}
	wantDesktopRefused(t, e.client(), pending.proof(code))
	wantDesktopRefused(t, e.client(), throughWindow.proof(windowCode))
	e.wantLogin("the owner's own login", owner, http.StatusOK)
	e.wantLogin("the desktop login made elsewhere", keptWindow, http.StatusOK)
	e.wantLogin("another person's login", alice, http.StatusOK)
	e.wantToken("the token made elsewhere", keptToken, true)
	e.wantToken("another person's token", aliceToken, true)

	wantMade(t, e.one(audit.AgentBrowserLoginEnded), 2, len(made))
	revoked := e.events(audit.AccessTokenRevoked)
	in := map[int64]int{}
	for _, r := range revoked {
		if r.WorkspaceID == nil || r.ActorID == nil || *r.ActorID != ownerID || len(r.Details) != 1 || r.Details["cascade"] != true || r.TargetCreatedAt == nil {
			t.Fatalf("revoked = %+v", r)
		}
		in[*r.WorkspaceID]++
	}
	if in[ws] != len(made)-1 || in[other] != 1 {
		t.Errorf("tokens revoked by workspace = %v", in)
	}
}

func (e *env) assistantToken(c *client, ws int64) string {
	e.t.Helper()
	rec := c.do(http.MethodPost, e.tokensPath(ws), map[string]any{"name": "studio", "assistant": map[string]any{"open": "ask"}})
	expect(e.t, rec, http.StatusCreated)
	return decode[TokenCreated](e.t, rec).Secret
}

func TestADesktopLoginThatLeftFirstStillPassesOnWhatItMade(t *testing.T) {
	for name, leave := range map[string]func(*env, *client){
		"signed out": func(e *env, c *client) { expect(e.t, c.do(http.MethodPost, "/api/logout", nil), http.StatusNoContent) },
		"revoked": func(e *env, c *client) {
			var id string
			for _, x := range e.sessionsOf(c) {
				if x.Current {
					id = x.ID
				}
			}
			owner := e.loginAs("owner@example.com", ownerPassword, firefoxMac)
			expect(e.t, owner.do(http.MethodDelete, "/api/me/sessions/"+id, nil), http.StatusNoContent)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, Options{})
			owner, ws := e.setup()
			ownerID := e.userID(owner)
			inBrowser := e.loginAs("owner@example.com", ownerPassword, safariIOS)
			window := e.desktopLoginBy(inBrowser)
			second, token := e.desktopLoginBy(window), e.accessToken(window, ws)
			leave(e, window)
			e.wantLogin("the second desktop login", second, http.StatusOK)
			e.wantToken("the token", token, true)

			e.endInBrowser(ownerID, inBrowser)
			e.wantLogin("the second desktop login", second, http.StatusUnauthorized)
			e.wantToken("the token", token, false)
			wantMade(t, e.one(audit.AgentBrowserLoginEnded), 1, 1)
		})
	}
}

func TestTwoLoginsOfOneChainInTheAgentsBrowserAreEachCountedOnce(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	first := e.loginAs("owner@example.com", ownerPassword, safariIOS)
	second := e.desktopLoginBy(first)
	e.accessToken(first, ws)
	e.accessToken(second, ws)
	e.accessToken(second, ws)
	e.endInBrowser(e.userID(owner), first, second)
	events := e.events(audit.AgentBrowserLoginEnded)
	if len(events) != 2 || e.tokenCount() != 0 {
		t.Fatalf("%d events and %d tokens left", len(events), e.tokenCount())
	}
	wantMade(t, events[0], 0, 2)
	wantMade(t, events[1], 0, 1)
}

func TestEndingALoginAnyOtherWayLeavesWhatItMade(t *testing.T) {
	for name, end := range map[string]func(*env, *client, *client){
		"signed out": func(e *env, _, c *client) {
			expect(e.t, c.do(http.MethodPost, "/api/logout", nil), http.StatusNoContent)
		},
		"expired": func(e *env, _, c *client) {
			e.run(`UPDATE sessions SET expires_at = '2026-01-01T00:00:00.000Z' WHERE token_hash = ?`, hashToken(c.cookie.Value))
			e.loginAs("owner@example.com", ownerPassword, firefoxMac)
		},
		"idle": func(e *env, owner, c *client) {
			e.run(`UPDATE sessions SET created_at = '2026-01-01T00:00:00.000Z', last_seen_at = '2026-01-01T00:00:00.000Z' WHERE token_hash = ?`, hashToken(c.cookie.Value))
			e.svc.SetSessionPolicy(SessionPolicy{Idle: time.Hour})
			e.loginAs("owner@example.com", ownerPassword, firefoxMac)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, Options{})
			owner, ws := e.setup()
			c := e.loginAs("owner@example.com", ownerPassword, safariIOS)
			window, token := e.desktopLoginBy(c), e.accessToken(c, ws)
			hash := hashToken(c.cookie.Value)
			end(e, owner, c)
			if n := e.count(`SELECT count(*) FROM sessions WHERE token_hash = ?`, hash); n != 0 {
				t.Fatal("the login didn't end")
			}
			e.wantLogin("the desktop login", window, http.StatusOK)
			e.wantToken("the token", token, true)
		})
	}
}

func TestSigningOutTheOtherLoginsLeavesTheirTokens(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	c := e.loginAs("owner@example.com", ownerPassword, safariIOS)
	window := e.desktopLoginBy(c)
	made, passedOn := e.accessToken(c, ws), e.accessToken(window, ws)
	expect(t, owner.do(http.MethodDelete, "/api/me/sessions", nil), http.StatusOK)
	e.wantLogin("the login", c, http.StatusUnauthorized)
	e.wantLogin("the desktop login, one of the others itself", window, http.StatusUnauthorized)
	e.wantToken("the token", made, true)
	e.wantToken("the desktop login's token", passedOn, true)
	if n := e.count(`SELECT count(*) FROM access_tokens WHERE made_by IS NOT NULL`); n != 0 {
		t.Errorf("%d tokens still name a login that is gone", n)
	}
}

func TestALoginOrTokenWithNoLinkStays(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	inBrowser := e.loginAs("owner@example.com", ownerPassword, safariIOS)
	window, token := e.desktopLoginBy(inBrowser), e.accessToken(inBrowser, ws)
	e.run(`UPDATE sessions SET made_by = NULL`)
	e.run(`UPDATE access_tokens SET made_by = NULL`)
	e.endInBrowser(e.userID(owner), inBrowser)
	e.wantLogin("the older desktop login", window, http.StatusOK)
	e.wantToken("the older token", token, true)
	wantMade(t, e.one(audit.AgentBrowserLoginEnded), 0, 0)
	if n := len(e.events(audit.AccessTokenRevoked)); n != 0 {
		t.Errorf("%d tokens recorded as revoked", n)
	}
}

func TestNoReplySaysWhichLoginMadeSomething(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	c := e.loginAs("owner@example.com", ownerPassword, safariIOS)
	e.desktopLoginBy(c)
	created := c.do(http.MethodPost, e.tokensPath(ws), map[string]string{"name": "laptop"})
	expect(t, created, http.StatusCreated)
	maker := e.sessionsOf(c)[0].ID
	if n := e.count(`SELECT count(*) FROM access_tokens WHERE made_by = ?`, maker) + e.count(`SELECT count(*) FROM sessions WHERE made_by = ?`, maker); n != 2 {
		t.Fatalf("%d links to the login, want 2", n)
	}
	for what, rec := range map[string]*httptest.ResponseRecorder{
		"the new token": created, "the tokens": owner.do(http.MethodGet, e.tokensPath(ws), nil), "the sessions": owner.do(http.MethodGet, "/api/me/sessions", nil),
	} {
		most := 0
		if what == "the sessions" {
			most = 1
		}
		if body := rec.Body.String(); strings.Contains(body, "made_by") || strings.Count(body, maker) != most {
			t.Errorf("%s say which login made them: %s", what, body)
		}
	}
}

func TestATokenAndTheEndOfItsLoginNeverMiss(t *testing.T) {
	setup := func(t *testing.T) (*env, *client, *client, int64) {
		e := newEnv(t, Options{})
		owner, ws := e.setup()
		return e, owner, e.loginAs("owner@example.com", ownerPassword, safariIOS), ws
	}
	once := func(e *env, at string, do func()) {
		e.svc.hook = func(point string) {
			if point == at {
				e.svc.hook = nil
				do()
			}
		}
		e.t.Cleanup(func() { e.svc.hook = nil })
	}
	t.Run("the login ends first", func(t *testing.T) {
		e, owner, c, ws := setup(t)
		ownerID, found := e.userID(owner), *c
		once(e, "token-requested", func() { e.endInBrowser(ownerID, &found) })
		rec := c.do(http.MethodPost, e.tokensPath(ws), map[string]string{"name": "laptop"})
		expect(t, rec, http.StatusUnauthorized)
		if got := errCode(t, rec); got != "not_logged_in" || e.tokenCount() != 0 || len(e.events(audit.AccessTokenCreated)) != 0 {
			t.Fatalf("%s, with %d tokens", got, e.tokenCount())
		}
	})
	t.Run("the token comes first", func(t *testing.T) {
		e, owner, c, ws := setup(t)
		ownerID := e.userID(owner)
		once(e, "agent-browser-logins-found", func() { e.accessToken(c, ws) })
		e.endInBrowser(ownerID, c)
		if len(e.events(audit.AccessTokenCreated)) != 1 || e.tokenCount() != 0 {
			t.Fatalf("%d tokens left", e.tokenCount())
		}
	})
	t.Run("at the same time", func(t *testing.T) {
		e, owner, c, ws := setup(t)
		ownerID := e.userID(owner)
		app := newDesktopApp()
		code := app.approvedBy(t, c)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for range 6 {
			tab := *c
			wg.Go(func() {
				<-start
				tab.do(http.MethodPost, e.tokensPath(ws), map[string]string{"name": "laptop"})
			})
		}
		window := e.client()
		wg.Go(func() {
			<-start
			window.do(http.MethodPost, desktopPath+"exchange", app.proof(code))
		})
		hash := browserHash(t, c)
		wg.Go(func() {
			<-start
			if n, err := e.svc.EndAgentBrowserLogins(t.Context(), ownerID, []string{hash}); n != 1 || err != nil {
				t.Errorf("%d logins ended, %v", n, err)
			}
		})
		close(start)
		wg.Wait()
		if tokens, logins := e.tokenCount(), e.count(`SELECT count(*) FROM sessions`); tokens != 0 || logins != 1 {
			t.Fatalf("%d tokens and %d logins left, want none and the owner's own", tokens, logins)
		}
	})
}

func TestAnAssistantsUnusedApprovalEndsWithTheLoginThatGaveIt(t *testing.T) {
	const issuer, callback, verifier = "https://example.com", "https://assistant.example/return", "abcdefghijklmnopqrstuvwxyzabcdefghijklmnopqrstuvwxyz"
	e := newEnv(t, Options{PublicURL: issuer})
	mux := http.NewServeMux()
	e.svc.Routes(mux)
	e.svc.AssistantRoutes(mux)
	e.h = e.svc.ClientAddr(CSRF(mux, RawBodyRoutes...))
	owner, ws := e.setup()
	ownerID := e.userID(owner)
	rec := e.client().do(http.MethodPost, "/oauth/register", map[string]any{"client_name": "Studio", "redirect_uris": []string{callback}})
	expect(t, rec, http.StatusCreated)
	clientID := decode[struct {
		ID string `json:"client_id"`
	}](t, rec).ID
	sum := sha256.Sum256([]byte(verifier))
	query := url.Values{"client_id": {clientID}, "redirect_uri": {callback}, "resource": {issuer + "/mcp"}, "response_type": {"code"},
		"code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}}
	exchange := func(c *client, between func()) *httptest.ResponseRecorder {
		t.Helper()
		rec := c.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/assistant-consent", ws),
			map[string]any{"query": query.Encode(), "allow": true, "assistant": map[string]any{"open": "ask"}})
		expect(t, rec, http.StatusOK)
		to, err := url.Parse(decode[AssistantConsent](t, rec).Redirect)
		if err != nil {
			t.Fatal(err)
		}
		between()
		r := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(url.Values{"client_id": {clientID}, "code": {to.Query().Get("code")},
			"code_verifier": {verifier}, "redirect_uri": {callback}, "resource": {issuer + "/mcp"}, "grant_type": {"authorization_code"}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return e.client().send(r)
	}
	inBrowser := e.loginAs("owner@example.com", ownerPassword, safariIOS)
	expect(t, exchange(inBrowser, func() { e.endInBrowser(ownerID, inBrowser) }), http.StatusBadRequest)
	wantMade(t, e.one(audit.AgentBrowserLoginEnded), 0, 1)

	inBrowser = e.loginAs("owner@example.com", ownerPassword, safariIOS)
	expect(t, exchange(inBrowser, func() { expect(t, inBrowser.do(http.MethodPost, "/api/logout", nil), http.StatusNoContent) }), http.StatusOK)
	if n := e.tokenCount(); n != 1 {
		t.Fatalf("%d tokens, want only the one approved before signing out", n)
	}
}
