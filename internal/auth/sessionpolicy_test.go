package auth

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"
)

const thirtyDays = 30 * 24 * time.Hour

func (e *env) lastSeen(c *client) string {
	e.t.Helper()
	var seen string
	if err := e.db.QueryRow(`SELECT COALESCE(last_seen_at, created_at) FROM sessions WHERE token_hash = ?`, hashToken(c.cookie.Value)).Scan(&seen); err != nil {
		e.t.Fatal(err)
	}
	return seen
}

func TestASessionIdlePastTheTimeoutIsRefusedOnItsNextRequest(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	member, _ := e.join(e.invite(owner, ws, "member@example.com", RoleMember), "Member")
	e.svc.SetSessionPolicy(SessionPolicy{Lifetime: thirtyDays, Idle: 30 * time.Minute})
	idle := e.loginAs("owner@example.com", ownerPassword, firefoxMac)
	busy := e.loginAs("owner@example.com", ownerPassword, safariIOS)

	for range 4 {
		e.advance(20 * time.Minute)
		expect(t, busy.do(http.MethodGet, "/api/me", nil), http.StatusOK)
		expect(t, member.do(http.MethodGet, "/api/me", nil), http.StatusOK)
	}
	expect(t, idle.do(http.MethodGet, "/api/me", nil), http.StatusUnauthorized)
	expect(t, busy.do(http.MethodGet, "/api/me", nil), http.StatusOK)
	expect(t, member.do(http.MethodGet, "/api/me", nil), http.StatusOK)

	fresh := e.loginAs("owner@example.com", ownerPassword, firefoxMac)
	expect(t, fresh.do(http.MethodGet, "/api/me", nil), http.StatusOK)
	if list := e.sessionsOf(fresh); len(list) != 2 {
		t.Fatalf("the list shows %d sessions, want the busy one and the new one: %+v", len(list), list)
	}
}

func TestASessionStaysAliveWhileItIsUsedWithinTheTimeout(t *testing.T) {
	e := newEnv(t, Options{})
	owner, _ := e.setup()
	e.svc.SetSessionPolicy(SessionPolicy{Lifetime: thirtyDays, Idle: 15 * time.Minute})
	for range 20 {
		e.advance(14 * time.Minute)
		expect(t, owner.do(http.MethodGet, "/api/me", nil), http.StatusOK)
	}
}

func TestASessionPastTheLifetimeIsRefusedHoweverMuchItIsUsed(t *testing.T) {
	e := newEnv(t, Options{})
	owner, _ := e.setup()
	e.svc.SetSessionPolicy(SessionPolicy{Lifetime: 2 * time.Hour})
	for range 7 {
		e.advance(15 * time.Minute)
		expect(t, owner.do(http.MethodGet, "/api/me", nil), http.StatusOK)
	}
	e.advance(16 * time.Minute)
	expect(t, owner.do(http.MethodGet, "/api/me", nil), http.StatusUnauthorized)
	expect(t, e.loginAs("owner@example.com", ownerPassword, firefoxMac).do(http.MethodGet, "/api/me", nil), http.StatusOK)
}

func TestAShorterLifetimeEndsASessionThatWasAlreadyOpen(t *testing.T) {
	e := newEnv(t, Options{})
	owner, _ := e.setup()
	e.advance(3 * time.Hour)
	expect(t, owner.do(http.MethodGet, "/api/me", nil), http.StatusOK)
	e.svc.SetSessionPolicy(SessionPolicy{Lifetime: 2 * time.Hour})
	expect(t, owner.do(http.MethodGet, "/api/me", nil), http.StatusUnauthorized)
}

func TestTheDefaultPolicyLeavesSessionsAsToday(t *testing.T) {
	e := newEnv(t, Options{})
	owner, _ := e.setup()
	e.advance(29 * 24 * time.Hour)
	expect(t, owner.do(http.MethodGet, "/api/me", nil), http.StatusOK)
	e.advance(25 * time.Hour)
	expect(t, owner.do(http.MethodGet, "/api/me", nil), http.StatusUnauthorized)
}

func TestAnAccessTokenIsNotASessionAndIgnoresTheSessionPolicy(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	token := e.accessToken(owner, ws)
	e.svc.SetSessionPolicy(SessionPolicy{Lifetime: time.Hour, Idle: 15 * time.Minute})
	e.advance(5 * time.Hour)
	expect(t, owner.do(http.MethodGet, "/api/me", nil), http.StatusUnauthorized)
	if code := e.withToken(token, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/members", ws), nil); code != http.StatusOK {
		t.Fatalf("the token got %d", code)
	}
}

func TestAWatchEndsWhenItsSessionGoesIdleAndDoesNotKeepItAlive(t *testing.T) {
	e := newEnv(t, Options{})
	e.setup()
	e.svc.SetSessionPolicy(SessionPolicy{Lifetime: thirtyDays, Idle: 30 * time.Minute})
	c := e.loginAs("owner@example.com", ownerPassword, firefoxMac)
	ctx, stop := e.svc.WatchSession(c.req(http.MethodGet, "/api/me", nil), 10*time.Millisecond)
	t.Cleanup(stop)
	seen := e.lastSeen(c)

	e.advance(20 * time.Minute)
	select {
	case <-ctx.Done():
		t.Fatal("the watch ended before the timeout")
	case <-time.After(150 * time.Millisecond):
	}
	if got := e.lastSeen(c); got != seen {
		t.Fatalf("the watch's own polling refreshed the session: %s -> %s", seen, got)
	}

	e.advance(11 * time.Minute)
	select {
	case <-ctx.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("the connection of a session idle past the timeout stayed open")
	}
}

func TestAWatchEndsWhenItsSessionPassesItsLifetime(t *testing.T) {
	e := newEnv(t, Options{})
	e.setup()
	e.svc.SetSessionPolicy(SessionPolicy{Lifetime: time.Hour})
	c := e.loginAs("owner@example.com", ownerPassword, firefoxMac)
	ctx, stop := e.svc.WatchSession(c.req(http.MethodGet, "/api/me", nil), 10*time.Millisecond)
	t.Cleanup(stop)
	e.advance(61 * time.Minute)
	select {
	case <-ctx.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("the connection of a session past its lifetime stayed open")
	}
}

func TestEndSessionsOutsideTheLifetimeAndTheIdleTimeoutOnly(t *testing.T) {
	e := newEnv(t, Options{})
	e.setup()
	e.advance(10 * time.Hour)
	young := e.loginAs("owner@example.com", ownerPassword, firefoxMac)
	e.advance(20 * time.Minute)
	expect(t, young.do(http.MethodGet, "/api/me", nil), http.StatusOK)
	tx, err := e.db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := EndSessionsOutside(context.Background(), tx, SessionPolicy{Lifetime: 5 * time.Hour, Idle: time.Hour}, e.svc.now()); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := e.db.QueryRow(`SELECT count(*) FROM sessions`).Scan(&left); err != nil || left != 1 {
		t.Fatalf("%d sessions left, %v: want only the young one", left, err)
	}
	expect(t, young.do(http.MethodGet, "/api/me", nil), http.StatusOK)
}
