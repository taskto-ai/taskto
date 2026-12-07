package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
)

func (s *stack) signInAgain(user, password string) string {
	s.t.Helper()
	rec := s.request(http.MethodPost, "/api/login", map[string]any{"email": user, "password": password}, sameOrigin(""))
	if rec.Code != http.StatusOK {
		s.t.Fatalf("second login = %d %s", rec.Code, rec.Body)
	}
	return sessionCookie(rec)
}

func (s *stack) sessionOf(cookie string) string {
	s.t.Helper()
	code, me := s.browser(cookie, http.MethodGet, "/api/me", nil)
	session, _ := me["session"].(string)
	if code != http.StatusOK || session == "" {
		s.t.Fatalf("GET /api/me = %d %v", code, me)
	}
	return session
}

func naming(cookie, session string) func(*http.Request) {
	return func(r *http.Request) {
		sameOrigin(cookie)(r)
		r.Header.Set(access.ExpectedSessionHeader, session)
	}
}

func TestAChangeSentUnderANewerLoginOfTheSameAccountIsRefusedBeforeAnythingIsLookedAt(t *testing.T) {
	s, _ := settingsStackWith(t, publicURLArgs, writableSettings...)
	first := s.alice.cookie
	held := s.sessionOf(first)
	second := s.signInAgain("alice@example.com", fakePassword)
	if second == first {
		t.Fatal("the second login reused the first session")
	}
	current := s.sessionOf(second)
	if current == held {
		t.Fatal("two logins share a public id")
	}
	body := withPassword(changes("provider_egress_workspace", "public"))

	rec := s.request(http.MethodPatch, settingsPath(s.one), body, naming(second, held))
	if rec.Code != http.StatusConflict || decode(rec)["code"] != "session_replaced" {
		t.Fatalf("a change that names the older login: %d %s", rec.Code, rec.Body)
	}
	if s.settingRows() != 0 || s.settingEvents() != 0 {
		t.Fatal("a refused change wrote")
	}

	wrongPassword := withPassword(changes("provider_egress_workspace", "public"), "password", "fake-wrong-password")
	rec = s.request(http.MethodPatch, settingsPath(s.one), wrongPassword, naming(second, held))
	if rec.Code != http.StatusConflict || decode(rec)["code"] != "session_replaced" {
		t.Fatalf("the login is compared before the password is: %d %s", rec.Code, rec.Body)
	}

	rec = s.request(http.MethodPatch, settingsPath(s.one), body, naming(second, current))
	if rec.Code != http.StatusOK || s.settingRows() != 1 || s.settingEvents() != 1 {
		t.Fatalf("a change that names the login that sends it: %d %s", rec.Code, rec.Body)
	}
}

func TestANamedLoginMustBeTheSessionThatSendsTheRequest(t *testing.T) {
	s := newStack(t)
	aliceSession := s.sessionOf(s.alice.cookie)
	bobSession := s.sessionOf(s.bob.cookie)
	token, _ := s.newToken(s.alice.cookie, s.one, "agent")

	spaces := "/api/workspaces/" + fmt.Sprint(s.one) + "/spaces"
	cases := []struct {
		name   string
		path   string
		with   func(*http.Request)
		status int
	}{
		{"its own login", "/api/me", naming(s.alice.cookie, aliceSession), http.StatusOK},
		{"another account's login", "/api/me", naming(s.alice.cookie, bobSession), http.StatusConflict},
		{"a login that does not exist", "/api/me", naming(s.alice.cookie, strings.Repeat("ab", 16)), http.StatusConflict},
		{"an access token, which has no login", spaces, func(r *http.Request) {
			bearer(token)(r)
			r.Header.Set(access.ExpectedSessionHeader, aliceSession)
		}, http.StatusForbidden},
		{"no session at all", "/api/me", naming("", aliceSession), http.StatusUnauthorized},
	}
	for _, c := range cases {
		rec := s.request(http.MethodGet, c.path, nil, c.with)
		if rec.Code != c.status {
			t.Errorf("%s: GET %s = %d %s, want %d", c.name, c.path, rec.Code, rec.Body, c.status)
		}
		if c.status == http.StatusConflict && decode(rec)["code"] != "session_replaced" {
			t.Errorf("%s: %s", c.name, rec.Body)
		}
		if c.status == http.StatusForbidden && decode(rec)["code"] != "token_refused" {
			t.Errorf("%s: %s", c.name, rec.Body)
		}
	}
	rec := s.request(http.MethodGet, "/api/me", nil, sameOrigin(s.alice.cookie))
	if rec.Code != http.StatusOK {
		t.Fatalf("no header: %d %s", rec.Code, rec.Body)
	}
}

func TestASaveNamingAReplacedLoginAndAStaleValueIsRefusedForTheLoginFirst(t *testing.T) {
	s, _ := settingsStackWith(t, nil, writableSettings...)
	path := settingsPath(s.one)
	held := s.sessionOf(s.alice.cookie)
	second := s.signInAgain("alice@example.com", fakePassword)
	current := s.sessionOf(second)
	if code, body := s.patchSettings(second, s.one, changes("push_contact", "mailto:b@example.org")); code != http.StatusOK {
		t.Fatalf("the other tab's save: %d %v", code, body)
	}
	rows, events := s.settingRows(), s.settingEvents()
	stale := expecting("push_contact", "mailto:a@example.org", "")

	rec := s.request(http.MethodPatch, path, stale, naming(second, held))
	if rec.Code != http.StatusConflict || decode(rec)["code"] != "session_replaced" {
		t.Fatalf("a replaced login with a stale value: %d %s", rec.Code, rec.Body)
	}
	if s.savedValue("push_contact") != "mailto:b@example.org" || s.settingRows() != rows || s.settingEvents() != events {
		t.Fatal("a refused save wrote")
	}

	rec = s.request(http.MethodPatch, path, stale, naming(second, current))
	if rec.Code != http.StatusConflict || decode(rec)["code"] != "server_setting_changed" {
		t.Fatalf("the current login with a stale value: %d %s", rec.Code, rec.Body)
	}
	if s.savedValue("push_contact") != "mailto:b@example.org" || s.settingRows() != rows || s.settingEvents() != events {
		t.Fatal("a refused save wrote")
	}

	fresh := expecting("push_contact", "mailto:a@example.org", "mailto:b@example.org")
	rec = s.request(http.MethodPatch, path, fresh, naming(second, current))
	if rec.Code != http.StatusOK || s.savedValue("push_contact") != "mailto:a@example.org" {
		t.Fatalf("the current login with the current value: %d %s", rec.Code, rec.Body)
	}
}
