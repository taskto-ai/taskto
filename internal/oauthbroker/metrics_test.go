package oauthbroker

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/oauthhandoff"
)

func distinctPeer(i int) string {
	return fmt.Sprintf("10.%d.%d.%d:1", i/62500, i/250%250, i%250+1)
}

func onlyCounted(t *testing.T, h *Handler, rt route, why reason, n uint64) {
	t.Helper()
	for r := route(0); r < routeCount; r++ {
		for w := reason(0); w < reasonCount; w++ {
			want := uint64(0)
			if r == rt && w == why {
				want = n
			}
			if got := h.metrics.refusals[r][w].Load(); got != want {
				t.Errorf("%s/%s counted %d, want %d", routeNames[r], reasonNames[w], got, want)
			}
		}
	}
}

func smallStoreHandler(t *testing.T, p Provider) *Handler {
	t.Helper()
	s, err := oauthhandoff.New(10, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return NewWithOptions(s, p, Options{Instances: testInstances()})
}

func repeatFrom(h http.Handler, n int, method, path, body string) {
	for i := 0; i < n; i++ {
		fromAddr(h, distinctPeer(i), method, path, body)
	}
}

func refreshFrom(h http.Handler, remote string) *httptest.ResponseRecorder {
	return refreshRequest(h, remote, "application/json", `{"refresh_token":"x"}`)
}

type clockProvider struct {
	fakeProvider
	advance func()
}

func (p *clockProvider) Exchange(ctx context.Context, code, verifier string) ([]byte, error) {
	p.advance()
	return p.fakeProvider.Exchange(ctx, code, verifier)
}

func TestEveryRefusalIsCountedOnceUnderItsRouteAndReason(t *testing.T) {
	t.Run("start over an address's limit", func(t *testing.T) {
		h, _ := gatedHandler(t)
		for i := 0; i < startAddressLimit; i++ {
			fromAddr(h, "192.0.2.1:1", "POST", "/start", "")
		}
		onlyCounted(t, h, routeStart, limitedAddress, 0)
		if w := fromAddr(h, "192.0.2.1:1", "POST", "/start", ""); w.Code != http.StatusTooManyRequests {
			t.Fatal(w.Code)
		}
		onlyCounted(t, h, routeStart, limitedAddress, 1)
	})
	t.Run("start over the total", func(t *testing.T) {
		h, _ := gatedHandler(t)
		repeatFrom(h, StartTotalLimit, "POST", "/start", "")
		if w := fromAddr(h, distinctPeer(StartTotalLimit), "POST", "/start", ""); w.Code != http.StatusTooManyRequests {
			t.Fatal(w.Code)
		}
		onlyCounted(t, h, routeStart, limitedTotal, 1)
	})
	t.Run("start with the store full", func(t *testing.T) {
		h := smallStoreHandler(t, &fakeProvider{})
		repeatFrom(h, 10, "POST", "/start", "")
		onlyCounted(t, h, routeStart, storeFull, 0)
		if w := fromAddr(h, distinctPeer(10), "POST", "/start", ""); w.Code != http.StatusServiceUnavailable {
			t.Fatal(w.Code)
		}
		onlyCounted(t, h, routeStart, storeFull, 1)
	})
	t.Run("start the provider gave no usable address for", func(t *testing.T) {
		h := smallStoreHandler(t, &fakeProvider{invalidURL: true})
		if w := fromAddr(h, "192.0.2.1:1", "POST", "/start", ""); w.Code != http.StatusServiceUnavailable {
			t.Fatal(w.Code)
		}
		onlyCounted(t, h, routeStart, unavailable, 1)
	})
	t.Run("callback over an address's limit", func(t *testing.T) {
		h, _ := gatedHandler(t)
		for i := 0; i < callbackAddressLimit; i++ {
			fromAddr(h, "192.0.2.1:1", "GET", "/callback?state=x", "")
		}
		if w := fromAddr(h, "192.0.2.1:1", "GET", "/callback?state=x", ""); w.Code != http.StatusTooManyRequests {
			t.Fatal(w.Code)
		}
		onlyCounted(t, h, routeCallback, limitedAddress, 1)
	})
	t.Run("callback over the total", func(t *testing.T) {
		h, _ := gatedHandler(t)
		repeatFrom(h, callbackTotalLimit, "GET", "/callback?state=x", "")
		if w := fromAddr(h, distinctPeer(callbackTotalLimit), "GET", "/callback?state=x", ""); w.Code != http.StatusTooManyRequests {
			t.Fatal(w.Code)
		}
		onlyCounted(t, h, routeCallback, limitedTotal, 1)
	})
	t.Run("callback while the address has its share of calls to the provider", func(t *testing.T) {
		h, _ := gatedHandler(t)
		for i := 0; i < upstreamPerAddress; i++ {
			if _, ok := h.upstream.acquire("192.0.2.1"); !ok {
				t.Fatal(i)
			}
		}
		if w := fromAddr(h, "192.0.2.1:1", "GET", "/callback?state=x", ""); w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != "1" {
			t.Fatal(w.Code)
		}
		onlyCounted(t, h, routeCallback, upstreamBusy, 1)
	})
	t.Run("callback whose handoff ended while the provider was asked", func(t *testing.T) {
		now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		s, err := oauthhandoff.NewWithClock(10, time.Minute, func() time.Time { return now })
		if err != nil {
			t.Fatal(err)
		}
		p := &clockProvider{advance: func() { now = now.Add(2 * time.Minute) }}
		h := NewWithOptions(s, p, Options{Instances: testInstances(), Now: func() time.Time { return now }})
		if w := fromAddr(h, "192.0.2.1:1", "POST", "/start", ""); w.Code != 200 {
			t.Fatal(w.Code)
		}
		if w := fromAddr(h, "192.0.2.1:1", "GET", "/callback?code=code&state="+p.state, ""); w.Code != http.StatusServiceUnavailable {
			t.Fatal(w.Code)
		}
		onlyCounted(t, h, routeCallback, unavailable, 1)
	})
	t.Run("result over an address's limit", func(t *testing.T) {
		h, _ := gatedHandler(t)
		for i := 0; i < resultAddressLimit; i++ {
			fromAddr(h, "192.0.2.1:1", "POST", "/result", `{"poll":"x"}`)
		}
		if w := fromAddr(h, "192.0.2.1:1", "POST", "/result", `{"poll":"x"}`); w.Code != http.StatusTooManyRequests {
			t.Fatal(w.Code)
		}
		onlyCounted(t, h, routeResult, limitedAddress, 1)
	})
	t.Run("result over the total", func(t *testing.T) {
		h, _ := gatedHandler(t)
		repeatFrom(h, resultTotalLimit, "POST", "/result", `{"poll":"x"}`)
		if w := fromAddr(h, distinctPeer(resultTotalLimit), "POST", "/result", `{"poll":"x"}`); w.Code != http.StatusTooManyRequests {
			t.Fatal(w.Code)
		}
		onlyCounted(t, h, routeResult, limitedTotal, 1)
	})
	t.Run("refresh over an address's limit", func(t *testing.T) {
		h := refreshHandler(t, &refreshingProvider{refresh: okRefresh}, time.Now)
		for i := 0; i < refreshAddressLimit; i++ {
			refreshFrom(h, "192.0.2.1:1")
		}
		if w := refreshFrom(h, "192.0.2.1:1"); w.Code != http.StatusTooManyRequests {
			t.Fatal(w.Code)
		}
		onlyCounted(t, h, routeRefresh, limitedAddress, 1)
	})
	t.Run("refresh over the total", func(t *testing.T) {
		h := refreshHandler(t, &refreshingProvider{refresh: okRefresh}, time.Now)
		for i := 0; i < refreshTotalLimit; i++ {
			refreshFrom(h, distinctPeer(i))
		}
		if w := refreshFrom(h, distinctPeer(refreshTotalLimit)); w.Code != http.StatusTooManyRequests {
			t.Fatal(w.Code)
		}
		onlyCounted(t, h, routeRefresh, limitedTotal, 1)
	})
	t.Run("refresh while the address has its share of calls to the provider", func(t *testing.T) {
		h := refreshHandler(t, &refreshingProvider{refresh: okRefresh}, time.Now)
		for i := 0; i < upstreamPerAddress; i++ {
			if _, ok := h.upstream.acquire("192.0.2.1"); !ok {
				t.Fatal(i)
			}
		}
		if w := refreshFrom(h, "192.0.2.1:1"); w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != "1" {
			t.Fatal(w.Code)
		}
		onlyCounted(t, h, routeRefresh, upstreamBusy, 1)
	})
	t.Run("refresh the provider could not answer", func(t *testing.T) {
		h := refreshHandler(t, &refreshingProvider{refresh: func(context.Context, string) ([]byte, error) {
			return nil, fmt.Errorf("provider down")
		}}, time.Now)
		if w := refreshFrom(h, "192.0.2.1:1"); w.Code != http.StatusBadGateway {
			t.Fatal(w.Code)
		}
		onlyCounted(t, h, routeRefresh, providerUnreachable, 1)
	})
}

func TestAnswersThatAreNotRefusalsAreNotCounted(t *testing.T) {
	h := refreshHandler(t, &refreshingProvider{refresh: func(context.Context, string) ([]byte, error) {
		return nil, ErrGoogleGrantRefused
	}}, time.Now)
	w := fromAddr(h, "192.0.2.1:1", "POST", "/start", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"poll"`) {
		t.Fatal(w.Code)
	}
	var started struct{ Poll string }
	if err := json.Unmarshal(w.Body.Bytes(), &started); err != nil || started.Poll == "" {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path, body string
		want               int
	}{
		{"POST", "/result", `{"poll":"` + started.Poll + `"}`, http.StatusAccepted},
		{"POST", "/result", `{"poll":"` + strings.Repeat("a", 43) + `"}`, http.StatusBadRequest},
		{"POST", "/result", `{`, http.StatusBadRequest},
		{"GET", "/callback?state=x", "", http.StatusBadRequest},
		{"GET", "/callback", "", http.StatusBadRequest},
		{"GET", "/nothing", "", http.StatusNotFound},
		{"POST", "/start?x=1", "", http.StatusBadRequest},
	} {
		if got := fromAddr(h, "192.0.2.1:1", tc.method, tc.path, tc.body); got.Code != tc.want {
			t.Fatalf("%s %s: %d, want %d", tc.method, tc.path, got.Code, tc.want)
		}
	}
	if got := refreshFrom(h, "192.0.2.1:1"); got.Code != http.StatusBadRequest {
		t.Fatalf("a refresh token the provider refuses: %d", got.Code)
	}
	if got := refreshRequest(h, "192.0.2.1:1", "text/plain", `{"refresh_token":"x"}`); got.Code != http.StatusBadRequest {
		t.Fatalf("a refresh sent as the wrong type: %d", got.Code)
	}
	onlyCounted(t, h, routeStart, limitedAddress, 0)
}

func TestMetricsListEveryClosedSeriesAndNothingFromARequest(t *testing.T) {
	h, _ := gatedHandler(t)
	sentinelPeer := "203.0.113.77:4242"
	for i := 0; i <= startAddressLimit; i++ {
		r := newRequest("POST", "/start", strings.NewReader(""))
		r.RemoteAddr = sentinelPeer
		r.Header.Set("X-Forwarded-For", "198.51.100.99")
		r.Header.Set("X-Sentinel", "sentinel-header-value")
		h.ServeHTTP(httptest.NewRecorder(), r)
	}
	refused := httptest.NewRequest("POST", "/result", strings.NewReader(`{"poll":"sentinel-poll-value"}`))
	refused.RemoteAddr = sentinelPeer
	refused.Header.Set("Authorization", "Bearer sentinel-credential-value."+testSecret)
	h.ServeHTTP(httptest.NewRecorder(), refused)
	fromAddr(h, sentinelPeer, "GET", "/callback?state=sentinel-state-value&code=sentinel-code-value", "")
	fromAddr(h, sentinelPeer, "POST", "/result", `{"poll":"sentinel-poll-value"}`)

	w := httptest.NewRecorder()
	h.Metrics().ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
	text := w.Body.String()
	for _, leaked := range []string{"203.0.113.77", "198.51.100.99", "4242", "sentinel", testSecret, testInstanceID} {
		if strings.Contains(text, leaked) {
			t.Fatalf("the metrics hold %q:\n%s", leaked, text)
		}
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("headers: %q %q", ct, w.Header().Get("Cache-Control"))
	}
	sample := regexp.MustCompile(`^taskto_oauth_broker_refusals_total\{route="(start|callback|result|refresh)",reason="(limited_address|limited_total|upstream_busy|store_full|unavailable|provider_unreachable|unauthorized)",status="(401|429|502|503)"\} [0-9]+$`)
	var samples []string
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		if strings.HasPrefix(line, "# HELP ") || strings.HasPrefix(line, "# TYPE ") {
			continue
		}
		if !sample.MatchString(line) {
			t.Fatalf("a line outside the closed series: %q", line)
		}
		samples = append(samples, line)
	}
	wantSeries := []string{
		`route="start",reason="unauthorized",status="401"`,
		`route="start",reason="limited_address",status="429"`,
		`route="start",reason="limited_total",status="429"`,
		`route="start",reason="store_full",status="503"`,
		`route="start",reason="unavailable",status="503"`,
		`route="callback",reason="limited_address",status="429"`,
		`route="callback",reason="limited_total",status="429"`,
		`route="callback",reason="upstream_busy",status="503"`,
		`route="callback",reason="unavailable",status="503"`,
		`route="result",reason="unauthorized",status="401"`,
		`route="result",reason="limited_address",status="429"`,
		`route="result",reason="limited_total",status="429"`,
		`route="refresh",reason="unauthorized",status="401"`,
		`route="refresh",reason="limited_address",status="429"`,
		`route="refresh",reason="limited_total",status="429"`,
		`route="refresh",reason="upstream_busy",status="503"`,
		`route="refresh",reason="provider_unreachable",status="502"`,
	}
	if len(samples) != len(wantSeries) {
		t.Fatalf("%d samples, want %d:\n%s", len(samples), len(wantSeries), text)
	}
	for i, labels := range wantSeries {
		if !strings.HasPrefix(samples[i], "taskto_oauth_broker_refusals_total{"+labels+"} ") {
			t.Errorf("sample %d is %q, want the labels %s", i, samples[i], labels)
		}
	}
	for _, want := range []string{
		`taskto_oauth_broker_refusals_total{route="start",reason="limited_address",status="429"} 1`,
		`taskto_oauth_broker_refusals_total{route="refresh",reason="provider_unreachable",status="502"} 0`,
		`taskto_oauth_broker_refusals_total{route="result",reason="unauthorized",status="401"} 1`,
		`taskto_oauth_broker_refusals_total{route="start",reason="unauthorized",status="401"} 0`,
		`taskto_oauth_broker_refusals_total{route="callback",reason="upstream_busy",status="503"} 0`,
	} {
		if !strings.Contains(text, want+"\n") {
			t.Errorf("no line %q in:\n%s", want, text)
		}
	}
}

func TestEverySeriesNamesAReasonWithItsStatus(t *testing.T) {
	seen := map[series]bool{}
	for _, s := range refusalSeries {
		if seen[s] {
			t.Errorf("%s/%s listed twice", routeNames[s.route], reasonNames[s.reason])
		}
		seen[s] = true
	}
	for rt := route(0); rt < routeCount; rt++ {
		for _, why := range []reason{limitedAddress, limitedTotal} {
			if !seen[series{rt, why}] {
				t.Errorf("%s has no %s series", routeNames[rt], reasonNames[why])
			}
		}
		if rt != routeCallback && !seen[series{rt, unauthorized}] {
			t.Errorf("%s has no unauthorized series", routeNames[rt])
		}
		if rt == routeCallback && seen[series{rt, unauthorized}] {
			t.Errorf("the callback needs no credential, so it has no unauthorized series")
		}
		for _, why := range []reason{} {
			if !seen[series{rt, why}] {
				t.Errorf("%s has no %s series", routeNames[rt], reasonNames[why])
			}
		}
	}
	for why := reason(0); why < reasonCount; why++ {
		if reasonNames[why] == "" || reasonStatus[why] == 0 {
			t.Errorf("reason %d has no name or status", why)
		}
	}
}
