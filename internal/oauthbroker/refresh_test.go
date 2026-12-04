package oauthbroker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/oauthhandoff"
)

const secretRefresh = "refresh-" + "credential-value"

type refreshingProvider struct {
	fakeProvider
	refresh func(ctx context.Context, token string) ([]byte, error)
	calls   int
	mu2     sync.Mutex
}

func (p *refreshingProvider) Refresh(ctx context.Context, token string) ([]byte, error) {
	p.mu2.Lock()
	p.calls++
	p.mu2.Unlock()
	return p.refresh(ctx, token)
}

func refreshHandler(t *testing.T, p Provider, now func() time.Time) *Handler {
	t.Helper()
	s, err := oauthhandoff.New(10, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	h := newHandler(s, p, now)
	h.instances = testInstances()
	return h
}

func refreshRequest(h http.Handler, remote, contentType, body string) *httptest.ResponseRecorder {
	r := newRequest(http.MethodPost, "/refresh", strings.NewReader(body))
	r.RemoteAddr = remote
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func okRefresh(context.Context, string) ([]byte, error) {
	return []byte(`{"access_token":"fresh"}`), nil
}

func TestRefreshReturnsTheProvidersResultForTheTokenSent(t *testing.T) {
	var got string
	p := &refreshingProvider{refresh: func(_ context.Context, token string) ([]byte, error) {
		got = token
		return []byte(`{"access_token":"fresh"}`), nil
	}}
	h := refreshHandler(t, p, time.Now)
	w := refreshRequest(h, "192.0.2.1:1000", "application/json", `{"refresh_token":"`+secretRefresh+`"}`)
	if w.Code != 200 || w.Body.String() != `{"access_token":"fresh"}` || got != secretRefresh {
		t.Fatalf("status %d, body matches %v, token matches %v", w.Code, w.Body.String() == `{"access_token":"fresh"}`, got == secretRefresh)
	}
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Type") != "application/json" {
		t.Fatal("headers")
	}
}

func TestRefreshIsNotServedWhenTheProviderCannotRefresh(t *testing.T) {
	h := refreshHandler(t, &fakeProvider{}, time.Now)
	if w := refreshRequest(h, "192.0.2.1:1000", "application/json", `{"refresh_token":"x"}`); w.Code != http.StatusNotFound {
		t.Fatal(w.Code)
	}
}

func TestRefreshRefusesMalformedRequests(t *testing.T) {
	p := &refreshingProvider{refresh: okRefresh}
	h := refreshHandler(t, p, time.Now)
	for name, tc := range map[string]struct{ contentType, body, target string }{
		"no content type":  {"", `{"refresh_token":"x"}`, "/refresh"},
		"form":             {"application/x-www-form-urlencoded", `{"refresh_token":"x"}`, "/refresh"},
		"empty token":      {"application/json", `{"refresh_token":""}`, "/refresh"},
		"missing token":    {"application/json", `{}`, "/refresh"},
		"unknown field":    {"application/json", `{"refresh_token":"x","extra":1}`, "/refresh"},
		"trailing data":    {"application/json", `{"refresh_token":"x"}{}`, "/refresh"},
		"not json":         {"application/json", `refresh_token=x`, "/refresh"},
		"token too long":   {"application/json", `{"refresh_token":"` + strings.Repeat("a", refreshTokenLimit+1) + `"}`, "/refresh"},
		"body over cap":    {"application/json", `{"refresh_token":"x"` + strings.Repeat(" ", refreshBodyLimit) + `}`, "/refresh"},
		"query in the url": {"application/json", `{"refresh_token":"x"}`, "/refresh?refresh_token=x"},
	} {
		r := newRequest(http.MethodPost, tc.target, strings.NewReader(tc.body))
		r.RemoteAddr = "192.0.2.1:1000"
		if tc.contentType != "" {
			r.Header.Set("Content-Type", tc.contentType)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d", name, w.Code)
		}
	}
	if p.calls != 0 {
		t.Fatal("provider called for a malformed request")
	}
	r := newRequest(http.MethodGet, "/refresh", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatal("GET served")
	}
}

func TestRefreshAnswersAreFixedAndNeverCarryTheToken(t *testing.T) {
	for name, tc := range map[string]struct {
		err    error
		data   []byte
		status int
		body   string
	}{
		"refused grant":  {err: ErrGoogleGrantRefused, status: 400, body: `{"error":"invalid_grant"}`},
		"upstream error": {err: errors.New("upstream said " + secretRefresh), status: 502, body: "unavailable"},
		"empty result":   {status: 502, body: "unavailable"},
		"invalid json":   {data: []byte(secretRefresh), status: 502, body: "unavailable"},
		"oversize":       {data: []byte(`"` + strings.Repeat("a", refreshResultLimit) + `"`), status: 502, body: "unavailable"},
	} {
		p := &refreshingProvider{refresh: func(context.Context, string) ([]byte, error) { return tc.data, tc.err }}
		h := refreshHandler(t, p, time.Now)
		w := refreshRequest(h, "192.0.2.1:1000", "application/json", `{"refresh_token":"`+secretRefresh+`"}`)
		if w.Code != tc.status || strings.TrimSpace(w.Body.String()) != tc.body {
			t.Fatalf("%s: status %d, body matches %v", name, w.Code, strings.TrimSpace(w.Body.String()) == tc.body)
		}
		for k, v := range w.Header() {
			if strings.Contains(strings.Join(v, ""), secretRefresh) || strings.Contains(k, secretRefresh) {
				t.Fatalf("%s: token in a header", name)
			}
		}
	}
}

func TestRefreshIsLimitedPerAddressAndInTotal(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	p := &refreshingProvider{refresh: okRefresh}
	h := refreshHandler(t, p, clock)
	for i := 0; i < refreshAddressLimit; i++ {
		if w := refreshRequest(h, "192.0.2.1:1000", "application/json", `{"refresh_token":"x"}`); w.Code != 200 {
			t.Fatal(i, w.Code)
		}
	}
	w := refreshRequest(h, "192.0.2.1:2000", "application/json", `{"refresh_token":"x"}`)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("address limit: %d", w.Code)
	}
	if w := refreshRequest(h, "192.0.2.2:1000", "application/json", `{"refresh_token":"x"}`); w.Code != 200 {
		t.Fatal("another address was refused")
	}
	now = now.Add(refreshWindow)
	if w := refreshRequest(h, "192.0.2.1:1000", "application/json", `{"refresh_token":"x"}`); w.Code != 200 {
		t.Fatal("limit did not reset")
	}

	p = &refreshingProvider{refresh: okRefresh}
	h = refreshHandler(t, p, clock)
	for i := 0; i < refreshTotalLimit; i++ {
		h.refreshGate.total.Take("all")
	}
	if w := refreshRequest(h, "198.51.100.9:1", "application/json", `{"refresh_token":"x"}`); w.Code != http.StatusTooManyRequests || p.calls != 0 {
		t.Fatalf("total limit: %d", w.Code)
	}
}

func TestRefreshLimitsAnIPv6SubnetAsOneClient(t *testing.T) {
	p := &refreshingProvider{refresh: okRefresh}
	h := refreshHandler(t, p, time.Now)
	for i := 0; i < refreshAddressLimit; i++ {
		refreshRequest(h, "[2001:db8:1:2:aaaa::1]:1", "application/json", `{"refresh_token":"x"}`)
	}
	if w := refreshRequest(h, "[2001:db8:1:2:bbbb::9]:1", "application/json", `{"refresh_token":"x"}`); w.Code != http.StatusTooManyRequests {
		t.Fatal(w.Code)
	}
}

func TestRefreshBoundsConcurrentUpstreamCalls(t *testing.T) {
	entered, release := make(chan struct{}, refreshConcurrency), make(chan struct{})
	p := &refreshingProvider{refresh: func(context.Context, string) ([]byte, error) {
		entered <- struct{}{}
		<-release
		return []byte(`{"access_token":"fresh"}`), nil
	}}
	h := refreshHandler(t, p, time.Now)
	var wg sync.WaitGroup
	for i := 0; i < refreshConcurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			refreshRequest(h, fmt.Sprintf("198.51.100.%d:1000", i+1), "application/json", `{"refresh_token":"x"}`)
		}()
	}
	for i := 0; i < refreshConcurrency; i++ {
		<-entered
	}
	w := refreshRequest(h, "192.0.2.9:1", "application/json", `{"refresh_token":"x"}`)
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" {
		t.Fatalf("over the cap: %d", w.Code)
	}
	close(release)
	wg.Wait()
	if w := refreshRequest(h, "192.0.2.9:1", "application/json", `{"refresh_token":"x"}`); w.Code != 200 {
		t.Fatal("slot not released")
	}
}

func TestRefreshUpstreamCallIsBounded(t *testing.T) {
	var deadline time.Time
	p := &refreshingProvider{refresh: func(ctx context.Context, _ string) ([]byte, error) {
		deadline, _ = ctx.Deadline()
		return []byte(`{"access_token":"fresh"}`), nil
	}}
	h := refreshHandler(t, p, time.Now)
	refreshRequest(h, "192.0.2.1:1000", "application/json", `{"refresh_token":"x"}`)
	if remaining := time.Until(deadline); deadline.IsZero() || remaining > refreshUpstreamBudget {
		t.Fatalf("deadline: %v", remaining)
	}
}
