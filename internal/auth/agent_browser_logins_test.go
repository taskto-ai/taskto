package auth

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/audit"
	agentchrome "taskto.ai/taskto/internal/browser"
)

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
	hashOf := func(c *client) string {
		t.Helper()
		login, ok := agentchrome.LoginOf(c.cookie.Name, c.cookie.Value)
		if !ok {
			t.Fatalf("a browser doesn't report the cookie %q", c.cookie.Name)
		}
		return login
	}

	if n := end() + end(strings.Repeat("0", 64)); n != 0 || len(e.events(audit.AgentBrowserLoginEnded)) != 0 {
		t.Fatalf("%d logins ended for no match, %d events", n, len(e.events(audit.AgentBrowserLoginEnded)))
	}
	ctx, stop := e.svc.WatchSession(inBrowser.req(http.MethodGet, "/api/me", nil), time.Hour)
	defer stop()
	if n := end(strings.Repeat("0", 64), hashOf(inBrowser)); n != 1 {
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
	if len(ev.Details) != 0 {
		t.Errorf("details = %v, want none", ev.Details)
	}

	if n := end(hashOf(alice)); n != 1 {
		t.Fatalf("another account's login in the browser: %d ended, want 1", n)
	}
	expect(t, alice.do(http.MethodGet, "/api/me", nil), http.StatusUnauthorized)
	ev = e.events(audit.AgentBrowserLoginEnded)[1]
	wantID(t, "actor", ev.ActorID, ownerID)
	wantID(t, "target", ev.TargetID, aliceID)
}
