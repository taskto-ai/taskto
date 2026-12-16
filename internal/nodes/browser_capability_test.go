package nodes

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/egress"
)

func TestBrowserCapabilityClosedUnlessPinnedAndEnabled(t *testing.T) {
	if _, err := homeForSites(cliowner.Account{}, []string{"site.test"}); err == nil {
		t.Fatal("missing account")
	}
	for _, bad := range [][]string{{""}, {"*"}, {".test"}, {"site..test"}, {"*.site.test"}, {"localhost"}, {"site.local"}, {"x.localhost"}, {"site.test:443"}, {"https://site.test"}, {"site.test/path"}, {"site.test", "SITE.TEST."}, {"site.test", "bad"}, {"127.0.0.1"}, {"[::1]"}, {"-site.test"}, {"site_.test"}, {`\\.\pipe\name`}} {
		if h, err := homeForSites(testAccount, bad); err == nil || h != nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	for _, sites := range [][]string{nil, {}, {"site.test"}} {
		home, err := homeForSites(testAccount, sites)
		if err != nil {
			t.Fatal(err)
		}
		var stopped atomic.Int32
		browsers := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
		api, stop := nodeBrowserAPI(testAccount, home, browsers, nodeWorkerAPI(nil), func() { stopped.Add(1) })
		call := func(method, path string, ids ...string) *httptest.ResponseRecorder {
			r := httptest.NewRequest(method, path, nil)
			for _, id := range ids {
				r.Header.Add(IdentityHeader, id)
			}
			w := httptest.NewRecorder()
			api.ServeHTTP(w, r)
			return w
		}
		id := testAccount.Identity
		for _, path := range []string{"/health", "/browser/users/7"} {
			for _, ids := range [][]string{nil, {"wrong"}, {id, id}} {
				if w := call("GET", path, ids...); w.Code != 404 || w.Header().Get(HomeConnectionHeader) != "" {
					t.Fatal(w.Code, w.Header())
				}
			}
		}
		if w := call("GET", "/health", id); w.Code != 200 || (w.Header().Get(HomeConnectionHeader) == "1") != (len(sites) > 0) {
			t.Fatal(w.Code, w.Header())
		}
		if w := call("GET", "/browser/users/7", id); w.Code != 204 || w.Header().Get(HomeConnectionHeader) != "" {
			t.Fatal(w.Code, w.Header())
		}
		if w := call("CONNECT", "site.test:443", "wrong"); w.Code != 404 {
			t.Fatal(w.Code)
		}
		if len(sites) == 0 {
			if w := call("CONNECT", "site.test:443", id); w.Code != 404 {
				t.Fatal(w.Code)
			}
		}
		stop()
		stop()
		if stopped.Load() != 1 || call("GET", "/health", id).Code != 404 || call("GET", "/browser/users/7", id).Code != 404 {
			t.Fatal("stop did not revoke access")
		}
	}
}

func TestBrowserCapabilityExactSiteBeforeDNSAndAddressCheckAfter(t *testing.T) {
	sites := []string{"Shop.Example.test"}
	home, err := homeForSites(testAccount, sites)
	if err != nil {
		t.Fatal(err)
	}
	sites[0] = "other.test"
	var resolved atomic.Int32
	home.dialer.Resolve = func(_ context.Context, _, host string) ([]netip.Addr, error) {
		if host != "shop.example.test." {
			t.Errorf("resolved %q", host)
		}
		resolved.Add(1)
		return []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("10.0.0.7"), netip.MustParseAddr("169.254.169.254"), netip.MustParseAddr("::1")}, nil
	}
	api, stop := nodeBrowserAPI(testAccount, home, http.NotFoundHandler(), nodeWorkerAPI(nil), func() {})
	defer stop()
	link := startHomeLink(t, api)
	headers := map[string]string{IdentityHeader: testAccount.Identity, "X-Taskto-Allow-LAN": "1", "X-Taskto-Home-Sites": "other.test"}
	for _, target := range []string{"other.test:443", "example.test:443", "evilshop.example.test:443", "sub.shop.example.test:443", "shop.example.test.evil.test:443", "127.0.0.1:443", "shop.example.test:22"} {
		if s := link.connect(t, target, headers); s.status != 403 {
			t.Fatal(target, s.status)
		}
	}
	if resolved.Load() != 0 {
		t.Fatal("resolved denied site")
	}
	for _, target := range []string{"SHOP.example.test.:443", "shop.example.test:80"} {
		if s := link.connect(t, target, headers); s.status != 403 {
			t.Fatal(target, s.status)
		}
	}
	if resolved.Load() != 2 || home.counterSnapshot().Streams != 0 {
		t.Fatal("address filter was skipped")
	}
}

func TestBrowserCapabilityRelayStopsOnRevocation(t *testing.T) {
	origin := startHomeOrigin(t)
	home, err := homeForSites(testAccount, []string{"site.test"})
	if err != nil {
		t.Fatal(err)
	}
	home.portIndex[origin.port()] = 0
	home.dialer.Policy = egress.MustParse("127.0.0.1")
	home.dialer.Resolve = func(_ context.Context, _, host string) ([]netip.Addr, error) {
		if host != "site.test." {
			return nil, errors.New("unexpected destination")
		}
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	api, stop := nodeBrowserAPI(testAccount, home, http.NotFoundHandler(), nodeWorkerAPI(nil), func() {})
	defer stop()
	link := startHomeLink(t, api)
	stream := link.connect(t, "site.test:"+strconv.Itoa(origin.port()), map[string]string{IdentityHeader: testAccount.Identity})
	if stream.status != 200 {
		t.Fatal(stream.status)
	}
	conn := origin.next(t)
	if _, err := stream.send.Write([]byte("ping")); err != nil || readN(t, conn, 4) != "ping" {
		t.Fatal(err)
	}
	if _, err := conn.Write([]byte("pong")); err != nil || readN(t, stream.body, 4) != "pong" {
		t.Fatal(err)
	}
	stop()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	waitFor(t, "stream teardown", func() bool { return home.counterSnapshot().Open == 0 })
}
