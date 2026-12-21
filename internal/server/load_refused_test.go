package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/serverkey"
)

type loadRoute struct {
	requests, success, clientError, serverError float64
}

func (s *stack) loadReport() map[string]any {
	s.t.Helper()
	code, body := s.browser(s.alice.cookie, http.MethodGet, loadPath(s.one), nil)
	if code != http.StatusOK {
		s.t.Fatalf("load = %d %v", code, body)
	}
	return body
}

func routeOf(body map[string]any, pattern string) loadRoute {
	routes, _ := body["routes"].([]any)
	for _, r := range routes {
		m := r.(map[string]any)
		if m["route"] != pattern {
			continue
		}
		c := m["classes"].(map[string]any)
		return loadRoute{
			requests:    m["requests"].(float64),
			success:     c["success"].(float64),
			clientError: c["client_error"].(float64),
			serverError: c["server_error"].(float64),
		}
	}
	return loadRoute{}
}

func TestLoadCountsARequestTheCSRFGuardRefuses(t *testing.T) {
	s := newStackDB(t, nil)
	before := routeOf(s.loadReport(), "csrf")
	rec := s.request(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/tokens", s.one), map[string]any{"name": "x"}, func(r *http.Request) {
		r.Header.Set("Sec-Fetch-Site", "cross-site")
		r.Header.Set("Cookie", "taskto_session="+s.alice.cookie)
	})
	if rec.Code != http.StatusForbidden || decode(rec)["code"] != "cross_origin" {
		t.Fatalf("cross-site write = %d %s", rec.Code, rec.Body)
	}
	rec = s.request(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/tokens", s.one), nil, func(r *http.Request) {
		sameOrigin(s.alice.cookie)(r)
		r.Header.Set("Content-Type", "text/plain")
		r.Body = http.NoBody
		r.ContentLength = 4
	})
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("wrong content type = %d %s", rec.Code, rec.Body)
	}
	after := routeOf(s.loadReport(), "csrf")
	if after.requests-before.requests != 2 || after.clientError-before.clientError != 2 {
		t.Fatalf("csrf before %+v after %+v", before, after)
	}
}

func TestLoadCountsAWrongAccountRefusalUnderTheAccountLabel(t *testing.T) {
	s := newStackDB(t, nil)
	before := routeOf(s.loadReport(), "account")
	rec := s.request(http.MethodGet, "/api/me", nil, func(r *http.Request) {
		sameOrigin(s.alice.cookie)(r)
		r.Header.Set(access.ExpectedUserHeader, fmt.Sprint(s.bob.id))
	})
	if rec.Code != http.StatusConflict || decode(rec)["code"] != "session_account_changed" {
		t.Fatalf("wrong account = %d %s", rec.Code, rec.Body)
	}
	rec = s.request(http.MethodGet, "/api/me", nil, func(r *http.Request) {
		r.Header.Set(access.ExpectedUserHeader, fmt.Sprint(s.alice.id))
	})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no login = %d %s", rec.Code, rec.Body)
	}
	after := routeOf(s.loadReport(), "account")
	if after.requests-before.requests != 2 || after.clientError-before.clientError != 2 {
		t.Fatalf("account before %+v after %+v", before, after)
	}
}

func TestLoadCountsAnAccountRequestThatPassesOnceUnderItsRoute(t *testing.T) {
	s := newStackDB(t, nil)
	const pattern = "GET /api/me"
	beforeReport := s.loadReport()
	before, account := routeOf(beforeReport, pattern), routeOf(beforeReport, "account")
	rec := s.request(http.MethodGet, "/api/me", nil, func(r *http.Request) {
		sameOrigin(s.alice.cookie)(r)
		r.Header.Set(access.ExpectedUserHeader, fmt.Sprint(s.alice.id))
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("matching account = %d %s", rec.Code, rec.Body)
	}
	afterReport := s.loadReport()
	if got := routeOf(afterReport, pattern).requests - before.requests; got != 1 {
		t.Fatalf("%s counted %v times", pattern, got)
	}
	if routeOf(afterReport, "account") != account {
		t.Fatal("a request the account check let through was counted under its label")
	}
}

func TestLoadCountsTheGatewayOnceWhetherItAnswersOrPassesOn(t *testing.T) {
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := newStackWith(t, func(o *Options) {
		o.Auth.Key = key
		o.Auth.PublicURL = publicOrigin
	})
	const pattern = "GET /api/me"
	beforeReport := s.loadReport()
	gateway, route := routeOf(beforeReport, "gateway"), routeOf(beforeReport, pattern)
	total := beforeReport["requests"].(float64)
	needle := "pub-needle-9913.example.org"
	for range 2 {
		rec := s.request(http.MethodGet, "/p/"+needle+"?q="+needle, nil, func(r *http.Request) {
			r.Host = needle
			r.Header.Set("X-Taskto-Publication", "1")
		})
		if rec.Code != http.StatusNotFound {
			t.Fatalf("gateway = %d %s", rec.Code, rec.Body)
		}
	}
	if rec := s.request(http.MethodGet, "/api/me", nil, sameOrigin(s.alice.cookie)); rec.Code != http.StatusOK {
		t.Fatalf("passed on = %d %s", rec.Code, rec.Body)
	}
	afterReport := s.loadReport()
	if got := routeOf(afterReport, "gateway"); got.requests-gateway.requests != 2 || got.clientError-gateway.clientError != 2 {
		t.Fatalf("gateway before %+v after %+v", gateway, got)
	}
	if got := routeOf(afterReport, pattern).requests - route.requests; got != 1 {
		t.Fatalf("a request the gateway passed on was counted %v times", got)
	}
	if got := afterReport["requests"].(float64) - total; got != 4 {
		t.Fatalf("requests grew by %v, want the two gateway answers, the passed request and the report's own read: %v", got, afterReport)
	}
}

func TestLoadLabelsOfRefusedRequestsKeepNothingOfThem(t *testing.T) {
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := newStackWith(t, func(o *Options) {
		o.Auth.Key = key
		o.Auth.PublicURL = publicOrigin
	})
	needle := "needle-5521"
	s.request(http.MethodPost, "/api/workspaces/"+needle+"/x?token="+needle, map[string]any{"v": needle}, func(r *http.Request) {
		r.Header.Set("Sec-Fetch-Site", "cross-site")
		r.Header.Set("Cookie", "taskto_session="+s.alice.cookie)
	})
	s.request(http.MethodGet, "/api/me?q="+needle, nil, func(r *http.Request) {
		sameOrigin(s.alice.cookie)(r)
		r.Header.Set(access.ExpectedUserHeader, fmt.Sprint(s.bob.id))
	})
	s.request(http.MethodGet, "/p/"+needle, nil, func(r *http.Request) {
		r.Host = needle + ".example.org"
		r.Header.Set("X-Taskto-Publication", "1")
	})
	code, body := s.browser(s.alice.cookie, http.MethodGet, loadPath(s.one), nil)
	if code != http.StatusOK {
		t.Fatalf("load = %d", code)
	}
	raw := fmt.Sprint(body)
	if strings.Contains(raw, needle) || strings.Contains(raw, s.alice.cookie) {
		t.Fatalf("a refused request left a trace: %s", raw)
	}
	for _, label := range []string{"csrf", "account", "gateway"} {
		if routeOf(body, label).requests != 1 {
			t.Errorf("%s counted %v times", label, routeOf(body, label).requests)
		}
	}
}
