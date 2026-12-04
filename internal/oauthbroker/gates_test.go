package oauthbroker

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/oauthhandoff"
	"taskto.ai/taskto/internal/ratelimit"
)

func gatedHandler(t *testing.T, trusted ...string) (*Handler, *fakeProvider) {
	t.Helper()
	s, err := oauthhandoff.New(5000, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	var prefixes []netip.Prefix
	for _, p := range trusted {
		prefixes = append(prefixes, netip.MustParsePrefix(p))
	}
	p := &fakeProvider{}
	return NewWithOptions(s, p, Options{Instances: testInstances(), TrustedProxies: prefixes}), p
}

func fromAddr(h http.Handler, remote, method, path, body string, forwarded ...string) *httptest.ResponseRecorder {
	r := newRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = remote
	for _, f := range forwarded {
		r.Header.Add("X-Forwarded-For", f)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestClientKey(t *testing.T) {
	h, _ := gatedHandler(t, "10.0.0.0/24", "2001:db8:aaaa::1/128")
	none, _ := gatedHandler(t)
	for _, tc := range []struct {
		name      string
		h         *Handler
		remote    string
		forwarded []string
		want      string
	}{
		{"no proxy trusted, a spoofed header is ignored", none, "192.0.2.1:1", []string{"203.0.113.7"}, "192.0.2.1"},
		{"an untrusted peer's header is ignored", h, "192.0.2.1:1", []string{"203.0.113.7"}, "192.0.2.1"},
		{"a trusted peer without a header is the peer", h, "10.0.0.1:1", nil, "10.0.0.1"},
		{"a trusted peer names the client", h, "10.0.0.1:1", []string{"203.0.113.7"}, "203.0.113.7"},
		{"the client is the first address from the right that is not trusted", h, "10.0.0.1:1", []string{"198.51.100.1, 203.0.113.7, 10.0.0.2"}, "203.0.113.7"},
		{"a header the client prepended does not win", h, "10.0.0.1:1", []string{"198.51.100.99", "203.0.113.7"}, "203.0.113.7"},
		{"a malformed entry left of a trusted hop falls back to the peer", h, "10.0.0.1:1", []string{"garbage", "10.0.0.2"}, "10.0.0.1"},
		{"a malformed entry in the same field falls back to the peer", h, "10.0.0.1:1", []string{"garbage, 10.0.0.2"}, "10.0.0.1"},
		{"an entry left of the client is never read, valid or not", h, "10.0.0.1:1", []string{"garbage, 203.0.113.7, 10.0.0.2"}, "203.0.113.7"},
		{"all hops trusted is the peer", h, "10.0.0.1:1", []string{"10.0.0.2, 10.0.0.3"}, "10.0.0.1"},
		{"an empty entry falls back to the peer", h, "10.0.0.1:1", []string{"203.0.113.7,"}, "10.0.0.1"},
		{"an IPv6 client counts as its /64", h, "10.0.0.1:1", []string{"2001:db8:1:2:aaaa::1"}, "2001:db8:1:2::/64"},
		{"a neighbour in the trusted proxy's /64 is not trusted", h, "[2001:db8:aaaa::2]:1", []string{"203.0.113.7"}, "2001:db8:aaaa::/64"},
		{"the trusted IPv6 proxy itself is believed", h, "[2001:db8:aaaa::1]:1", []string{"203.0.113.7"}, "203.0.113.7"},
		{"an IPv4-mapped peer is matched as IPv4", h, "[::ffff:10.0.0.1]:1", []string{"203.0.113.7"}, "203.0.113.7"},
	} {
		r := newRequest("POST", "/start", nil)
		r.RemoteAddr = tc.remote
		for _, f := range tc.forwarded {
			r.Header.Add("X-Forwarded-For", f)
		}
		if got := tc.h.clientKey(r); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestAnUntrustedPeerCannotChooseItsBucket(t *testing.T) {
	h, _ := gatedHandler(t, "10.0.0.1/32")
	for i := 0; i < startAddressLimit; i++ {
		if w := fromAddr(h, "192.0.2.1:1", "POST", "/start", "", fmt.Sprintf("203.0.113.%d", i+1)); w.Code != 200 {
			t.Fatal(i, w.Code)
		}
	}
	if w := fromAddr(h, "192.0.2.1:1", "POST", "/start", "", "203.0.113.200"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("a new forwarded address gave a new bucket: %d", w.Code)
	}
}

func TestClientsBehindATrustedProxyHaveTheirOwnBuckets(t *testing.T) {
	h, _ := gatedHandler(t, "10.0.0.1/32")
	for i := 0; i < startAddressLimit; i++ {
		if w := fromAddr(h, "10.0.0.1:1", "POST", "/start", "", "203.0.113.1"); w.Code != 200 {
			t.Fatal(i, w.Code)
		}
	}
	if w := fromAddr(h, "10.0.0.1:1", "POST", "/start", "", "203.0.113.1"); w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("limit: %d", w.Code)
	}
	if w := fromAddr(h, "10.0.0.1:1", "POST", "/start", "", "203.0.113.2"); w.Code != 200 {
		t.Fatalf("another client behind the proxy shared the bucket: %d", w.Code)
	}
}

func TestTheSameKeyIsUsedByEveryLimitedRoute(t *testing.T) {
	h, _ := gatedHandler(t, "10.0.0.1/32")
	for i := 0; i < resultAddressLimit; i++ {
		fromAddr(h, "10.0.0.1:1", "POST", "/result", `{"poll":"x"}`, "203.0.113.1")
	}
	if w := fromAddr(h, "10.0.0.1:1", "POST", "/result", `{"poll":"x"}`, "203.0.113.1"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("result: %d", w.Code)
	}
	if w := fromAddr(h, "10.0.0.1:1", "POST", "/result", `{"poll":"x"}`, "203.0.113.2"); w.Code == http.StatusTooManyRequests {
		t.Fatal("result: a second client was limited")
	}
	for i := 0; i < callbackAddressLimit; i++ {
		fromAddr(h, "10.0.0.1:1", "GET", "/callback?state=x", "", "203.0.113.1")
	}
	if w := fromAddr(h, "10.0.0.1:1", "GET", "/callback?state=x", "", "203.0.113.1"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("callback: %d", w.Code)
	}
	if w := fromAddr(h, "10.0.0.1:1", "GET", "/callback?state=x", "", "203.0.113.2"); w.Code == http.StatusTooManyRequests {
		t.Fatal("callback: a second client was limited")
	}
}

func TestOneAddressOverItsLimitLeavesTheTotalForOthers(t *testing.T) {
	h, _ := gatedHandler(t)
	for i := 0; i < StartTotalLimit+100; i++ {
		fromAddr(h, "192.0.2.1:1", "POST", "/start", "")
	}
	for i := 0; i < startAddressLimit; i++ {
		if w := fromAddr(h, "192.0.2.2:1", "POST", "/start", ""); w.Code != 200 {
			t.Fatalf("another address was refused after %d: %d", i, w.Code)
		}
	}
}

func TestAddressWindowsAreNotMadeOnceTheTotalIsUsed(t *testing.T) {
	h, _ := gatedHandler(t)
	for a := 0; a < StartTotalLimit/startAddressLimit; a++ {
		for i := 0; i < startAddressLimit; i++ {
			fromAddr(h, fmt.Sprintf("192.0.2.%d:1", a+1), "POST", "/start", "")
		}
	}
	before := h.startGate.byAddress.Len()
	for a := 0; a < 500; a++ {
		if w := fromAddr(h, fmt.Sprintf("198.51.%d.%d:1", a/200, a%200+1), "POST", "/start", ""); w.Code != http.StatusTooManyRequests {
			t.Fatalf("over the total: %d", w.Code)
		}
	}
	if got := h.startGate.byAddress.Len(); got != before {
		t.Fatalf("address windows grew from %d to %d past the total", before, got)
	}
}

func TestTheStartAllowanceNeverFillsTheStore(t *testing.T) {
	lifetime := 10 * time.Minute
	s, err := oauthhandoff.New(MinCapacity(lifetime), lifetime)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	h := NewWithOptions(s, &fakeProvider{}, Options{Instances: testInstances(), Now: func() time.Time { return now }})
	started := 0
	for window := 0; window <= 10; window++ {
		for a := 0; a < StartTotalLimit/startAddressLimit; a++ {
			for i := 0; i < startAddressLimit; i++ {
				if w := fromAddr(h, fmt.Sprintf("192.0.2.%d:1", a+1), "POST", "/start", ""); w.Code == 200 {
					started++
				} else if w.Code != http.StatusTooManyRequests {
					t.Fatalf("window %d: %d", window, w.Code)
				}
			}
		}
		now = now.Add(time.Minute)
	}
	if started != 11*StartTotalLimit {
		t.Fatalf("started %d", started)
	}
}

func TestMinCapacityCoversTheStartAllowanceOverALifetime(t *testing.T) {
	for lifetime, want := range map[time.Duration]int{time.Minute: 600, 90 * time.Second: 900, 10 * time.Minute: 3300, 15 * time.Minute: 4800, time.Second: 600} {
		if got := MinCapacity(lifetime); got != want {
			t.Errorf("%v: %d, want %d", lifetime, got, want)
		}
	}
}

func TestADeniedResultConsumesNothing(t *testing.T) {
	h, p, poll := setup(t)
	if w := request(h, "GET", "/callback?state="+p.state+"&code=code", ""); w.Code != 200 {
		t.Fatal(w.Code)
	}
	for i := 0; i < resultAddressLimit; i++ {
		fromAddr(h, "192.0.2.50:1", "POST", "/result", `{"poll":"x"}`)
	}
	body := `{"poll":"` + poll + `"}`
	if w := fromAddr(h, "192.0.2.50:1", "POST", "/result", body); w.Code != http.StatusTooManyRequests {
		t.Fatalf("denied result: %d", w.Code)
	}
	if w := fromAddr(h, "192.0.2.51:1", "POST", "/result", body); w.Code != 200 {
		t.Fatalf("the ready result was consumed by a denied request: %d", w.Code)
	}
}

func TestADeniedCallbackDoesNotClaimTheState(t *testing.T) {
	h, p, poll := setup(t)
	for i := 0; i < callbackAddressLimit; i++ {
		fromAddr(h, "192.0.2.50:1", "GET", "/callback?state=x", "")
	}
	target := "/callback?state=" + p.state + "&code=code"
	if w := fromAddr(h, "192.0.2.50:1", "GET", target, ""); w.Code != http.StatusTooManyRequests || p.calls != 0 {
		t.Fatalf("denied callback: %d, provider calls %d", w.Code, p.calls)
	}
	if w := fromAddr(h, "192.0.2.51:1", "GET", target, ""); w.Code != 200 || p.calls != 1 {
		t.Fatalf("the state was claimed by a denied request: %d, provider calls %d", w.Code, p.calls)
	}
	if w := request(h, "POST", "/result", `{"poll":"`+poll+`"}`); w.Code != 200 {
		t.Fatal(w.Code)
	}
}

func TestACallbackOverTheUpstreamBudgetLeavesTheStateForARetry(t *testing.T) {
	h, p, _ := setup(t)
	var held []func()
	for a := 0; a < refreshConcurrency/upstreamPerAddress; a++ {
		for i := 0; i < upstreamPerAddress; i++ {
			release, ok := h.upstream.acquire(fmt.Sprintf("held-%d", a))
			if !ok {
				t.Fatal("could not take a slot")
			}
			held = append(held, release)
		}
	}
	target := "/callback?state=" + p.state + "&code=code"
	if w := fromAddr(h, "192.0.2.60:1", "GET", target, ""); w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" || p.calls != 0 {
		t.Fatalf("over the budget: %d, provider calls %d", w.Code, p.calls)
	}
	for _, release := range held {
		release()
	}
	if w := fromAddr(h, "192.0.2.61:1", "GET", target, ""); w.Code != 200 || p.calls != 1 {
		t.Fatalf("the retry from another address: %d, provider calls %d", w.Code, p.calls)
	}
}

func TestOneAddressCannotTakeEveryUpstreamSlot(t *testing.T) {
	h, p, _ := setup(t)
	var held []func()
	for i := 0; i < upstreamPerAddress; i++ {
		release, ok := h.upstream.acquire("192.0.2.70")
		if !ok {
			t.Fatal("could not take a slot")
		}
		held = append(held, release)
	}
	if _, ok := h.upstream.acquire("192.0.2.70"); ok {
		t.Fatal("one address took more than its share")
	}
	if w := fromAddr(h, "192.0.2.70:1", "GET", "/callback?state="+p.state+"&code=code", ""); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("same address: %d", w.Code)
	}
	if release, ok := h.upstream.acquire("192.0.2.71"); !ok {
		t.Fatal("another address was refused")
	} else {
		release()
	}
	for _, release := range held {
		release()
	}
	if len(h.upstream.byAddress) != 0 || h.upstream.used != 0 {
		t.Fatalf("slots left behind: %d in use, %d addresses", h.upstream.used, len(h.upstream.byAddress))
	}
}

func TestARefreshAndACallbackShareTheUpstreamBudget(t *testing.T) {
	entered, release := make(chan struct{}, refreshConcurrency), make(chan struct{})
	p := &refreshingProvider{refresh: func(_ context.Context, _ string) ([]byte, error) {
		entered <- struct{}{}
		<-release
		return []byte(`{"access_token":"fresh"}`), nil
	}}
	h := refreshHandler(t, p, time.Now)
	done := make(chan struct{})
	for i := 0; i < upstreamPerAddress; i++ {
		go func() {
			refreshRequest(h, "192.0.2.80:1", "application/json", `{"refresh_token":"x"}`)
			done <- struct{}{}
		}()
	}
	for i := 0; i < upstreamPerAddress; i++ {
		<-entered
	}
	if w := fromAddr(h, "192.0.2.80:1", "GET", "/callback?state=x&code=y", ""); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("a callback from an address whose slots refreshes hold: %d", w.Code)
	}
	close(release)
	for i := 0; i < upstreamPerAddress; i++ {
		<-done
	}
}

func TestARestartedBrokerKnowsNoEarlierHandoff(t *testing.T) {
	first, p, poll := setup(t)
	if w := request(first, "GET", "/callback?state="+p.state+"&code=code", ""); w.Code != 200 {
		t.Fatal(w.Code)
	}
	second, _ := gatedHandler(t)
	if w := request(second, "POST", "/result", `{"poll":"`+poll+`"}`); w.Code != 400 {
		t.Fatalf("a new process answered an old poll: %d", w.Code)
	}
	if w := request(second, "GET", "/callback?state="+p.state+"&code=code", ""); w.Code != 400 {
		t.Fatalf("a new process took an old state: %d", w.Code)
	}
	if w := request(second, "POST", "/start", ""); w.Code != 200 {
		t.Fatalf("start after a restart: %d", w.Code)
	}
}

func TestAHandoffLivesItsLifetimeFromTheReservationThatChargedItsStart(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		callbackAt time.Duration
		want       int
	}{
		"alive until a lifetime after the charge": {59 * time.Second, 200},
		"over a lifetime after the charge":        {time.Minute, 400},
	} {
		now, step := base, 10*time.Second
		clock := func() time.Time {
			t := now
			now = now.Add(step)
			return t
		}
		s, err := oauthhandoff.NewWithClock(MinCapacity(time.Minute), time.Minute, clock)
		if err != nil {
			t.Fatal(err)
		}
		p := &fakeProvider{}
		h := NewWithOptions(s, p, Options{Instances: testInstances(), Now: clock})
		h.startGate.total = ratelimit.New(1, refreshWindow, clock)
		if w := fromAddr(h, "192.0.2.1:1", "POST", "/start", ""); w.Code != 200 {
			t.Fatalf("%s: start: %d", name, w.Code)
		}
		now, step = base, 0
		admitted, wait := h.startGate.total.Take("all")
		if admitted {
			t.Fatalf("%s: the one-request total admitted a second start", name)
		}
		charged := base.Add(wait - refreshWindow)
		now = charged.Add(tc.callbackAt)
		if w := request(h, "GET", "/callback?state="+p.state+"&code=code", ""); w.Code != tc.want {
			t.Errorf("%s: callback answered %d, want %d", name, w.Code, tc.want)
		}
	}
}

func TestTheCallbackAndResultTotalsAreExactAcrossAddresses(t *testing.T) {
	for _, tc := range []struct {
		name, method, path string
		perAddress, total  int
	}{
		{"callback", "GET", "/callback?state=x", 60, 600},
		{"result", "POST", "/result", 240, 6000},
	} {
		h, _ := gatedHandler(t)
		for i := 0; i < tc.total; i++ {
			addr := fmt.Sprintf("192.0.%d.%d:1", i/tc.perAddress, i/tc.perAddress%250+1)
			if w := fromAddr(h, addr, tc.method, tc.path, `{"poll":"x"}`); w.Code == http.StatusTooManyRequests {
				t.Fatalf("%s: request %d of %d was refused", tc.name, i+1, tc.total)
			}
		}
		if w := fromAddr(h, "198.51.100.1:1", tc.method, tc.path, `{"poll":"x"}`); w.Code != http.StatusTooManyRequests {
			t.Fatalf("%s: the request after the total was admitted: %d", tc.name, w.Code)
		}
	}
}

func TestAGivenBackReservationDoesNotReachANewerWindowOfTheTotal(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	totalNow := base
	replaceTotal := false
	var g gate
	g.total = ratelimit.New(10, refreshWindow, func() time.Time { return totalNow })
	g.byAddress = ratelimit.New(1, refreshWindow, func() time.Time {
		if replaceTotal {
			totalNow = totalNow.Add(2 * refreshWindow)
			g.total.Take("all")
		}
		return base
	})
	if _, _, _, ok := g.admit("203.0.113.1"); !ok {
		t.Fatal("the address's first request was refused")
	}
	replaceTotal = true
	if _, _, _, ok := g.admit("203.0.113.1"); ok {
		t.Fatal("an address over its limit was admitted")
	}
	if used := g.total.Used(); used != 1 {
		t.Fatalf("the total's current window holds %d, want the one request made in it: a refusal's give-back reached a window it wasn't taken in", used)
	}
}
