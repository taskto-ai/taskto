package auth

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
)

func (s *ssoEnv) callback(b *browser, q url.Values) *httptest.ResponseRecorder {
	s.t.Helper()
	code := s.idp.issue(q.Get("nonce"), q.Get("code_challenge"), verified("owner@example.com"))
	return b.do(http.MethodGet, "/api/sso/fake/callback?state="+url.QueryEscape(q.Get("state"))+"&code="+code, nil)
}

func (s *ssoEnv) ssoCookies(b *browser) int {
	n := 0
	for name := range b.cookies {
		if strings.HasPrefix(name, s.svc.ssoCookiePrefix()) {
			n++
		}
	}
	return n
}

func TestSSOTwoAttemptsInOneBrowserBothComplete(t *testing.T) {
	s := newSSOEnv(t)
	s.setup()
	b := s.browser()
	qa := s.start(b, "/a")
	qb := s.start(b, "/b")
	if qa.Get("state") == qb.Get("state") || s.ssoCookies(b) != 2 {
		t.Fatalf("states %q, %q; %d sign-in cookies", qa.Get("state"), qb.Get("state"), s.ssoCookies(b))
	}

	s.wantLogin(b, s.callback(b, qb), "/b", "owner@example.com")
	s.wantLogin(b, s.callback(b, qa), "/a", "owner@example.com")
	if s.ssoCookies(b) != 0 {
		t.Fatalf("%d sign-in cookies left after both callbacks", s.ssoCookies(b))
	}
}

func TestSSOAnAbandonedStartLeavesAnotherAttemptsCallbackWorking(t *testing.T) {
	s := newSSOEnv(t)
	s.setup()

	t.Run("the abandoned start came later", func(t *testing.T) {
		b := s.browser()
		q := s.start(b, "/real")
		s.start(b, "/abandoned")
		s.wantLogin(b, s.callback(b, q), "/real", "owner@example.com")
	})
	t.Run("the abandoned start came first", func(t *testing.T) {
		b := s.browser()
		s.start(b, "/abandoned")
		q := s.start(b, "/real")
		s.wantLogin(b, s.callback(b, q), "/real", "owner@example.com")
	})
}

func TestSSOAnAttemptsStateNeedsItsOwnCookie(t *testing.T) {
	s := newSSOEnv(t)
	s.setup()

	t.Run("another attempt's cookie under this attempt's name", func(t *testing.T) {
		b := s.browser()
		qa := s.start(b, "/a")
		qb := s.start(b, "/b")
		forged := s.svc.ssoCookie(s.svc.ssoCookieName(qa.Get("state")), qb.Get("state"), int(ssoTTL/time.Second))
		b.cookies[forged.Name] = forged
		s.wantFailure(s.callback(b, qa), apierr.CodeSSOExpired)
	})
	t.Run("only another attempt's cookie", func(t *testing.T) {
		b := s.browser()
		qa := s.start(b, "/a")
		qb := s.start(b, "/b")
		delete(b.cookies, s.svc.ssoCookieName(qa.Get("state")))
		s.wantFailure(s.callback(b, qa), apierr.CodeSSOExpired)
		s.wantLogin(b, s.callback(b, qb), "/b", "owner@example.com")
	})
	t.Run("a state started in another browser", func(t *testing.T) {
		victim, attacker := s.browser(), s.browser()
		s.start(victim, "")
		qa := s.start(attacker, "")
		s.wantFailure(s.callback(victim, qa), apierr.CodeSSOExpired)
		s.wantLogin(attacker, s.callback(attacker, qa), "/", "owner@example.com")
	})
}

func TestSSOAnAttemptsCallbackIsRefusedOnceUsedOrExpired(t *testing.T) {
	s := newSSOEnv(t)
	s.setup()

	t.Run("replayed", func(t *testing.T) {
		b := s.browser()
		q := s.start(b, "")
		saved := *b.cookies[s.svc.ssoCookieName(q.Get("state"))]
		s.wantLogin(b, s.callback(b, q), "/", "owner@example.com")
		b.cookies[saved.Name] = &saved
		s.wantFailure(s.callback(b, q), apierr.CodeSSOExpired)
	})
	t.Run("expired", func(t *testing.T) {
		b := s.browser()
		q := s.start(b, "")
		s.advance(ssoTTL + time.Second)
		s.wantFailure(s.callback(b, q), apierr.CodeSSOExpired)
	})
	t.Run("an expired attempt beside a live one", func(t *testing.T) {
		b := s.browser()
		old := s.start(b, "/old")
		s.advance(ssoTTL - time.Minute)
		live := s.start(b, "/live")
		s.advance(2 * time.Minute)
		s.wantFailure(s.callback(b, old), apierr.CodeSSOExpired)
		s.wantLogin(b, s.callback(b, live), "/live", "owner@example.com")
	})
}

func TestSSOACallbackClearsOnlyItsOwnAttemptsCookie(t *testing.T) {
	s := newSSOEnv(t)
	s.setup()
	b := s.browser()
	qa := s.start(b, "/a")
	qb := s.start(b, "/b")

	s.wantLogin(b, s.callback(b, qa), "/a", "owner@example.com")
	if b.cookies[s.svc.ssoCookieName(qa.Get("state"))] != nil {
		t.Fatal("the used attempt's cookie was kept")
	}
	if c := b.cookies[s.svc.ssoCookieName(qb.Get("state"))]; c == nil || c.Value != qb.Get("state") {
		t.Fatalf("the other attempt's cookie %+v", c)
	}
	s.wantLogin(b, s.callback(b, qb), "/b", "owner@example.com")
}

func TestSSOACallbackToAnotherProviderKeepsTheAttemptsCookie(t *testing.T) {
	s := newSSOEnv(t)
	s.setup()
	b := s.browser()
	q := s.start(b, "")
	s.svc.sso.byID["other"] = &ssoClient{cfg: SSOProvider{ID: "other"}}
	defer delete(s.svc.sso.byID, "other")

	rec := b.do(http.MethodGet, "/api/sso/other/callback?state="+url.QueryEscape(q.Get("state"))+"&code=x", nil)
	s.wantFailure(rec, apierr.CodeSSOExpired)
	if b.cookies[s.svc.ssoCookieName(q.Get("state"))] == nil {
		t.Fatal("the cookie was cleared by a callback that consumed nothing")
	}
	s.wantLogin(b, s.callback(b, q), "/", "owner@example.com")
}

func TestSSOABrowserKeepsAtMostSomeAttemptsAndDropsTheOldest(t *testing.T) {
	s := newSSOEnv(t)
	s.setup()
	b := s.browser()
	var all []url.Values
	for i := 0; i < ssoMaxPerBrowser+4; i++ {
		s.advance(time.Second)
		all = append(all, s.start(b, ""))
	}
	if n := s.ssoCookies(b); n != ssoMaxPerBrowser {
		t.Fatalf("%d sign-in cookies, want %d", n, ssoMaxPerBrowser)
	}
	pending := func() int {
		s.svc.sso.mu.Lock()
		defer s.svc.sso.mu.Unlock()
		return len(s.svc.sso.pending)
	}
	if n := pending(); n != ssoMaxPerBrowser {
		t.Fatalf("%d pending logins, want %d", n, ssoMaxPerBrowser)
	}

	oldest := all[0]
	oldestName := s.svc.ssoCookieName(oldest.Get("state"))
	b.cookies[oldestName] = s.svc.ssoCookie(oldestName, oldest.Get("state"), int(ssoTTL/time.Second))
	s.wantFailure(s.callback(b, oldest), apierr.CodeSSOExpired)
	for _, q := range all[len(all)-ssoMaxPerBrowser:] {
		s.wantLogin(b, s.callback(b, q), "/", "owner@example.com")
	}
}

func TestSSOAStartClearsTheCookiesOfAttemptsTheServerForgot(t *testing.T) {
	s := newSSOEnv(t)
	s.setup()
	b := s.browser()
	old := s.start(b, "")
	s.advance(ssoTTL + time.Second)
	fresh := s.start(b, "")

	if n := s.ssoCookies(b); n != 1 {
		t.Fatalf("%d sign-in cookies, want only the new attempt's", n)
	}
	if b.cookies[s.svc.ssoCookieName(old.Get("state"))] != nil {
		t.Fatal("the expired attempt's cookie was kept")
	}
	s.wantLogin(b, s.callback(b, fresh), "/", "owner@example.com")
}
