package browser

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/egress"
)

type echoTarget struct {
	ln       net.Listener
	accepted atomic.Int64
	mu       sync.Mutex
	conns    []net.Conn
}

func newEchoTarget(t *testing.T) *echoTarget {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	e := &echoTarget{ln: ln}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			e.accepted.Add(1)
			e.mu.Lock()
			e.conns = append(e.conns, c)
			e.mu.Unlock()
			go func() { _, _ = io.Copy(c, c) }()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		e.mu.Lock()
		defer e.mu.Unlock()
		for _, c := range e.conns {
			_ = c.Close()
		}
	})
	return e
}

func (e *echoTarget) port() int { return e.ln.Addr().(*net.TCPAddr).Port }

func (e *echoTarget) addr() string { return e.ln.Addr().String() }

type httpTarget struct {
	srv      *httptest.Server
	accepted atomic.Int64
	mu       sync.Mutex
	headers  []http.Header
	paths    []string
}

func newHTTPTarget(t *testing.T, handler func(w http.ResponseWriter, r *http.Request)) *httpTarget {
	t.Helper()
	h := &httpTarget{}
	h.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.headers = append(h.headers, r.Header.Clone())
		h.paths = append(h.paths, r.URL.Path)
		h.mu.Unlock()
		if handler != nil {
			handler(w, r)
			return
		}
		_, _ = io.WriteString(w, "target")
	}))
	h.srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			h.accepted.Add(1)
		}
	}
	h.srv.Start()
	t.Cleanup(h.srv.Close)
	return h
}

func (h *httpTarget) port() int { return h.srv.Listener.Addr().(*net.TCPAddr).Port }

func (h *httpTarget) hostport() string { return h.srv.Listener.Addr().String() }

func (h *httpTarget) requests() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.paths)
}

func startTestFilter(t *testing.T, cfg FilterConfig) *Filter {
	t.Helper()
	f, err := StartFilter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func (f *Filter) credentials() string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(filterUser+":"+f.secret))
}

func proxyHeader(auth string) string {
	if auth == "" {
		return ""
	}
	return "Proxy-Authorization: " + auth + "\r\n"
}

func connectRequest(target, auth string) string {
	return "CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n" + proxyHeader(auth) + "\r\n"
}

func getRequest(rawURL, auth string, extra ...string) string {
	u := strings.TrimPrefix(strings.TrimPrefix(rawURL, "http://"), "https://")
	host, _, _ := strings.Cut(u, "/")
	return "GET " + rawURL + " HTTP/1.1\r\nHost: " + host + "\r\n" + proxyHeader(auth) + strings.Join(extra, "") + "\r\n"
}

type proxied struct {
	status int
	header http.Header
	body   string
	raw    string
	conn   net.Conn
	br     *bufio.Reader
}

func sendToFilter(t *testing.T, f *Filter, request string) *proxied {
	t.Helper()
	conn, err := net.DialTimeout("tcp", f.Addr(), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	method := strings.SplitN(request, " ", 2)[0]
	resp, err := http.ReadResponse(br, &http.Request{Method: method})
	if err != nil {
		t.Fatalf("no answer to %q: %v", strings.SplitN(request, "\r\n", 2)[0], err)
	}
	p := &proxied{status: resp.StatusCode, header: resp.Header, conn: conn, br: br}
	if method != http.MethodConnect || resp.StatusCode >= 300 {
		body, err := io.ReadAll(resp.Body)
		if err != nil && !isReset(err) {
			t.Fatalf("the body of the answer: %v", err)
		}
		p.body = string(body)
	}
	_ = resp.Body.Close()
	var raw strings.Builder
	for k, v := range resp.Header {
		raw.WriteString(k + ": " + strings.Join(v, ",") + "\n")
	}
	p.raw = raw.String() + p.body + resp.Status
	return p
}

func TestFilterIsListeningWhenStarted(t *testing.T) {
	f := startTestFilter(t, FilterConfig{})
	host, _, err := net.SplitHostPort(f.Addr())
	if err != nil || host != "127.0.0.1" {
		t.Fatalf("the filter listens on %q: %v", f.Addr(), err)
	}
	conn, err := net.DialTimeout("tcp", f.Addr(), time.Second)
	if err != nil {
		t.Fatalf("a filter that was returned is not listening: %v", err)
	}
	_ = conn.Close()
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if conn, err := net.DialTimeout("tcp", f.Addr(), time.Second); err == nil {
		_ = conn.Close()
		t.Fatal("a closed filter still accepts connections")
	}
}

func TestFilterNeedsTheSecret(t *testing.T) {
	site := newHTTPTarget(t, nil)
	echo := newEchoTarget(t)
	f := startTestFilter(t, FilterConfig{AllowLAN: true, ports: []int{site.port(), echo.port()}})
	other := startTestFilter(t, FilterConfig{})
	wrongUser := "Basic " + base64.StdEncoding.EncodeToString([]byte("someone:"+f.secret))
	tests := []struct{ name, auth string }{
		{"none", ""},
		{"another filter's secret", other.credentials()},
		{"another user", wrongUser},
		{"a prefix of the secret", f.credentials()[:len(f.credentials())-1]},
		{"the secret and more", f.credentials() + "x"},
		{"the bare secret", f.secret},
		{"bearer", "Bearer " + f.secret},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before, beforeEcho := site.requests(), echo.accepted.Load()
			plain := sendToFilter(t, f, getRequest("http://"+site.hostport()+"/", tt.auth))
			tunnel := sendToFilter(t, f, connectRequest(echo.addr(), tt.auth))
			for kind, p := range map[string]*proxied{"plain": plain, "tunnel": tunnel} {
				if p.status != http.StatusProxyAuthRequired || p.header.Get("Proxy-Authenticate") == "" {
					t.Errorf("%s with %s: %d, %v", kind, tt.name, p.status, p.header)
				}
			}
			if site.requests() != before || echo.accepted.Load() != beforeEcho {
				t.Errorf("a request without the secret reached a target")
			}
		})
	}
	plain := sendToFilter(t, f, getRequest("http://"+site.hostport()+"/", f.credentials()))
	tunnel := sendToFilter(t, f, connectRequest(echo.addr(), f.credentials()))
	if plain.status != http.StatusOK || plain.body != "target" || tunnel.status != http.StatusOK {
		t.Fatalf("with the secret: %d %q, %d", plain.status, plain.body, tunnel.status)
	}
}

func TestFilterStripsTheSecretBeforeForwarding(t *testing.T) {
	site := newHTTPTarget(t, nil)
	f := startTestFilter(t, FilterConfig{AllowLAN: true, ports: []int{site.port()}})
	second := "Proxy-Authorization: " + f.credentials() + "\r\n"
	p := sendToFilter(t, f, getRequest("http://"+site.hostport()+"/", f.credentials(), second, "Authorization: Basic b3JpZ2luOm9rYXk=\r\n"))
	if p.status != http.StatusOK {
		t.Fatalf("status %d", p.status)
	}
	site.mu.Lock()
	defer site.mu.Unlock()
	if len(site.headers) != 1 {
		t.Fatalf("%d requests", len(site.headers))
	}
	for name, values := range site.headers[0] {
		for _, v := range values {
			if strings.Contains(v, f.secret) || strings.Contains(strings.ToLower(name), "proxy") {
				t.Errorf("the upstream saw %s: %s", name, v)
			}
		}
	}
	if site.headers[0].Get("Authorization") != "Basic b3JpZ2luOm9rYXk=" {
		t.Errorf("the origin's own Authorization header was changed: %v", site.headers[0])
	}
}

func TestFilterErrorsCarryNoSecret(t *testing.T) {
	site := newHTTPTarget(t, nil)
	closed := newEchoTarget(t)
	_ = closed.ln.Close()
	f := startTestFilter(t, FilterConfig{ports: []int{site.port(), closed.port()}})
	lan := startTestFilter(t, FilterConfig{AllowLAN: true, ports: []int{site.port(), closed.port()}})
	requests := map[string]struct {
		f   *Filter
		req string
	}{
		"refused address":   {f, connectRequest(site.hostport(), f.credentials())},
		"refused plain":     {f, getRequest("http://"+site.hostport()+"/", f.credentials())},
		"refused port":      {f, connectRequest("example.test:8080", f.credentials())},
		"nothing listening": {lan, connectRequest(closed.addr(), lan.credentials())},
		"plain, nothing":    {lan, getRequest("http://"+closed.addr()+"/", lan.credentials())},
		"bad authority":     {f, connectRequest("no-port", f.credentials())},
		"no secret":         {f, connectRequest(site.hostport(), "")},
	}
	for name, tt := range requests {
		p := sendToFilter(t, tt.f, tt.req)
		if p.status < 400 {
			t.Errorf("%s: %d", name, p.status)
		}
		if strings.Contains(p.raw, tt.f.secret) || p.body != "" {
			t.Errorf("%s answered with text: %q", name, p.raw)
		}
	}
}

func TestNetworkFlagsAreClosed(t *testing.T) {
	f := startTestFilter(t, FilterConfig{})
	want := []string{
		"--proxy-server=http://" + f.Addr(),
		"--proxy-bypass-list=<-loopback>",
		"--webrtc-ip-handling-policy=disable_non_proxied_udp",
		"--host-resolver-rules=MAP * ~NOTFOUND , EXCLUDE 127.0.0.1",
	}
	got := f.ChromeFlags()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("flags %q, want %q", got, want)
	}
	for _, flag := range got {
		if strings.Contains(flag, f.secret) {
			t.Errorf("the secret is in %q", flag)
		}
	}
}

func TestFilterRefusesSpecialAddresses(t *testing.T) {
	site := newHTTPTarget(t, nil)
	echo := newEchoTarget(t)
	resolve := func(_ context.Context, _, host string) ([]netip.Addr, error) {
		switch host {
		case "inside.test", "rebind.test", "metadata.test":
			return mustAddrs("127.0.0.1"), nil
		case "mixed.test":
			return mustAddrs("10.1.2.3", "127.0.0.1"), nil
		case "decimal.test", "2130706433", "0x7f.1", "017700000001":
			return mustAddrs("127.0.0.1"), nil
		}
		return nil, fmt.Errorf("no such host")
	}
	f := startTestFilter(t, FilterConfig{ports: []int{site.port(), echo.port()}, resolve: resolve})
	hosts := []string{
		"127.0.0.1", "[::1]", "[::ffff:127.0.0.1]", "[64:ff9b::7f00:1]", "[2002:7f00:1::]",
		"10.0.0.5", "172.16.0.1", "192.168.1.1", "169.254.169.254", "100.64.0.1", "[fd00::1]", "[fe80::1]",
		"0.0.0.0", "224.0.0.1", "[::ffff:10.0.0.1]", "[64:ff9b::a00:1]",
		"inside.test", "rebind.test", "metadata.test", "mixed.test", "decimal.test", "2130706433", "0x7f.1", "017700000001",
	}
	for _, host := range hosts {
		for _, port := range []int{site.port(), echo.port()} {
			target := net.JoinHostPort(strings.Trim(host, "[]"), fmt.Sprint(port))
			tunnel := sendToFilter(t, f, connectRequest(target, f.credentials()))
			plain := sendToFilter(t, f, getRequest("http://"+target+"/", f.credentials()))
			if tunnel.status != http.StatusForbidden || plain.status != http.StatusForbidden {
				t.Errorf("%s: tunnel %d, plain %d", target, tunnel.status, plain.status)
			}
		}
	}
	if site.accepted.Load() != 0 || echo.accepted.Load() != 0 {
		t.Fatalf("a target was connected to: %d and %d connections", site.accepted.Load(), echo.accepted.Load())
	}
}

func TestFilterRefusesOtherPorts(t *testing.T) {
	site := newHTTPTarget(t, nil)
	echo := newEchoTarget(t)
	for name, cfg := range map[string]FilterConfig{"public": {}, "lan": {AllowLAN: true}} {
		t.Run(name, func(t *testing.T) {
			f := startTestFilter(t, cfg)
			for _, port := range []int{site.port(), echo.port(), 22, 25, 8080, 0, 65535} {
				tunnel := sendToFilter(t, f, connectRequest(fmt.Sprintf("127.0.0.1:%d", port), f.credentials()))
				plain := sendToFilter(t, f, getRequest(fmt.Sprintf("http://127.0.0.1:%d/", port), f.credentials()))
				if tunnel.status != http.StatusForbidden || plain.status != http.StatusForbidden {
					t.Errorf("port %d: tunnel %d, plain %d", port, tunnel.status, plain.status)
				}
			}
			if site.accepted.Load() != 0 || echo.accepted.Load() != 0 {
				t.Fatal("a port the filter does not allow was connected to")
			}
		})
	}
}

func TestFilterRefusesOtherSchemes(t *testing.T) {
	site := newHTTPTarget(t, nil)
	f := startTestFilter(t, FilterConfig{AllowLAN: true, ports: []int{site.port()}})
	host := site.hostport()
	for _, req := range []string{
		getRequest("https://"+host+"/", f.credentials()),
		getRequest("ftp://"+host+"/", f.credentials()),
		"GET /path HTTP/1.1\r\nHost: " + host + "\r\nProxy-Authorization: " + f.credentials() + "\r\n\r\n",
	} {
		if p := sendToFilter(t, f, req); p.status != http.StatusForbidden {
			t.Errorf("%q: %d", strings.SplitN(req, "\r\n", 2)[0], p.status)
		}
	}
	if site.requests() != 0 {
		t.Fatal("a request with another scheme reached the origin")
	}
}

func TestFilterDoesNotFollowRedirects(t *testing.T) {
	var second atomic.Int64
	site := newHTTPTarget(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/second" {
			second.Add(1)
			return
		}
		http.Redirect(w, r, "/second", http.StatusFound)
	})
	f := startTestFilter(t, FilterConfig{AllowLAN: true, ports: []int{site.port()}})
	p := sendToFilter(t, f, getRequest("http://"+site.hostport()+"/first", f.credentials()))
	if p.status != http.StatusFound || p.header.Get("Location") != "/second" {
		t.Fatalf("the redirect: %d %v", p.status, p.header)
	}
	if second.Load() != 0 {
		t.Fatal("the filter followed a redirect")
	}
}

func TestFilterStripsHopByHopHeaders(t *testing.T) {
	site := newHTTPTarget(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Connection", "X-Reply-Hop")
		w.Header().Set("X-Reply-Hop", "1")
		w.Header().Set("Keep-Alive", "timeout=5")
		w.Header().Set("Proxy-Authenticate", "Basic realm=\"origin\"")
		w.Header().Set("X-Kept", "yes")
		_, _ = io.WriteString(w, "ok")
	})
	f := startTestFilter(t, FilterConfig{AllowLAN: true, ports: []int{site.port()}})
	p := sendToFilter(t, f, getRequest("http://"+site.hostport()+"/", f.credentials(),
		"Connection: X-Hop, keep-alive\r\n", "X-Hop: 1\r\n", "Keep-Alive: timeout=5\r\n", "Proxy-Connection: keep-alive\r\n",
		"TE: trailers\r\n", "Upgrade: websocket\r\n", "X-Kept: yes\r\n"))
	if p.status != http.StatusOK {
		t.Fatalf("status %d", p.status)
	}
	site.mu.Lock()
	got := site.headers[0]
	site.mu.Unlock()
	for _, name := range []string{"X-Hop", "Keep-Alive", "Proxy-Connection", "Te", "Upgrade", "Proxy-Authorization"} {
		if got.Get(name) != "" {
			t.Errorf("%s reached the origin: %v", name, got)
		}
	}
	if got.Get("X-Kept") != "yes" {
		t.Errorf("an end-to-end header was lost: %v", got)
	}
	for _, name := range []string{"X-Reply-Hop", "Keep-Alive", "Proxy-Authenticate"} {
		if p.header.Get(name) != "" {
			t.Errorf("%s reached the browser: %v", name, p.header)
		}
	}
	if p.header.Get("X-Kept") != "yes" {
		t.Errorf("a reply header was lost: %v", p.header)
	}
}

func TestAllowLanChangesOnlyTheAddressPolicy(t *testing.T) {
	site := newHTTPTarget(t, nil)
	echo := newEchoTarget(t)
	public := startTestFilter(t, FilterConfig{ports: []int{site.port(), echo.port()}})
	lan := startTestFilter(t, FilterConfig{AllowLAN: true, ports: []int{site.port(), echo.port()}})

	if p := sendToFilter(t, public, getRequest("http://"+site.hostport()+"/", public.credentials())); p.status != http.StatusForbidden {
		t.Fatalf("without --allow-lan: %d", p.status)
	}
	if p := sendToFilter(t, lan, getRequest("http://"+site.hostport()+"/", lan.credentials())); p.status != http.StatusOK {
		t.Fatalf("with --allow-lan: %d", p.status)
	}
	if p := sendToFilter(t, lan, connectRequest(echo.addr(), lan.credentials())); p.status != http.StatusOK {
		t.Fatalf("a tunnel with --allow-lan: %d", p.status)
	}

	closedPort := fmt.Sprintf("127.0.0.1:%d", 8080)
	still := map[string]string{
		"another port, tunnel": connectRequest(closedPort, lan.credentials()),
		"another port, plain":  getRequest("http://"+closedPort+"/", lan.credentials()),
		"another scheme":       getRequest("https://"+site.hostport()+"/", lan.credentials()),
	}
	for name, req := range still {
		if p := sendToFilter(t, lan, req); p.status != http.StatusForbidden {
			t.Errorf("%s with --allow-lan: %d", name, p.status)
		}
	}
	noSecret := map[string]string{
		"plain":  getRequest("http://"+site.hostport()+"/", ""),
		"tunnel": connectRequest(echo.addr(), ""),
	}
	for name, req := range noSecret {
		if p := sendToFilter(t, lan, req); p.status != http.StatusProxyAuthRequired {
			t.Errorf("%s without the secret with --allow-lan: %d", name, p.status)
		}
	}
}

func TestFilterIgnoresEnvironmentProxies(t *testing.T) {
	decoy := newEchoTarget(t)
	t.Setenv("HTTP_PROXY", "http://"+decoy.addr())
	t.Setenv("http_proxy", "http://"+decoy.addr())
	t.Setenv("HTTPS_PROXY", "http://"+decoy.addr())
	t.Setenv("ALL_PROXY", "http://"+decoy.addr())
	site := newHTTPTarget(t, nil)
	onlyLoopback := egress.MustParse("127.0.0.1")
	resolve := func(_ context.Context, _, host string) ([]netip.Addr, error) {
		if host == "site.test" {
			return mustAddrs("127.0.0.1"), nil
		}
		return nil, fmt.Errorf("no such host")
	}
	lanPolicy := egress.Any
	for name, cfg := range map[string]FilterConfig{
		"allowlist": {policy: &onlyLoopback, resolve: resolve, ports: []int{site.port()}},
		"lan":       {policy: &lanPolicy, ports: []int{site.port()}},
	} {
		f := startTestFilter(t, cfg)
		if f.tr.Proxy != nil {
			t.Errorf("%s: the filter's transport takes a proxy from the environment", name)
		}
	}
	f := startTestFilter(t, FilterConfig{policy: &onlyLoopback, resolve: resolve, ports: []int{site.port()}})
	p := sendToFilter(t, f, getRequest(fmt.Sprintf("http://site.test:%d/", site.port()), f.credentials()))
	if p.status != http.StatusOK || p.body != "target" {
		t.Fatalf("%d %q", p.status, p.body)
	}
	if decoy.accepted.Load() != 0 {
		t.Fatal("the filter sent a request to the proxy named in the environment")
	}
}

func TestFilterConnectionLimit(t *testing.T) {
	echo := newEchoTarget(t)
	f := startTestFilter(t, FilterConfig{AllowLAN: true, ports: []int{echo.port()}, maxConns: 2})
	var held []*proxied
	for range 2 {
		p := sendToFilter(t, f, connectRequest(echo.addr(), f.credentials()))
		if p.status != http.StatusOK {
			t.Fatalf("status %d", p.status)
		}
		held = append(held, p)
	}
	third, err := net.DialTimeout("tcp", f.Addr(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer third.Close()
	_, _ = io.WriteString(third, connectRequest(echo.addr(), f.credentials()))
	_ = third.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
	if n, _ := third.Read(make([]byte, 16)); n != 0 {
		t.Fatal("a third connection was served while two were open and the limit was two")
	}
	_ = held[0].conn.Close()
	_ = third.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 12)
	if _, err := io.ReadFull(third, buf); err != nil || !strings.HasPrefix(string(buf), "HTTP/1.1 200") {
		t.Fatalf("after one closed, the third wasn't served: %q %v", buf, err)
	}
}

func TestFilterHeaderCap(t *testing.T) {
	site := newHTTPTarget(t, nil)
	f := startTestFilter(t, FilterConfig{AllowLAN: true, ports: []int{site.port()}})
	for name, big := range map[string]string{
		"far over":              "X-Big: " + strings.Repeat("a", 4*filterMaxHeader) + "\r\n",
		"just over":             "X-Big: " + strings.Repeat("a", filterMaxHeader+1024) + "\r\n",
		"padding Go trims away": "X-Pad:" + strings.Repeat(" ", filterMaxHeader+300) + "a\r\n",
		"many small headers":    strings.Repeat("X-N: a\r\n", filterMaxHeader/8+100),
	} {
		p := sendToFilter(t, f, getRequest("http://"+site.hostport()+"/", f.credentials(), big))
		if p.status != http.StatusRequestHeaderFieldsTooLarge {
			t.Fatalf("%s: status %d", name, p.status)
		}
	}
	if site.requests() != 0 {
		t.Fatal("a request with oversized headers was forwarded")
	}
	ok := sendToFilter(t, f, getRequest("http://"+site.hostport()+"/", f.credentials(), "X-Big: "+strings.Repeat("a", filterMaxHeader/2)+"\r\n"))
	if ok.status != http.StatusOK {
		t.Fatalf("a request under the cap: status %d", ok.status)
	}
}

func TestFilterKeepsATunnelThatOnlyReceives(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		for range 10 {
			if _, err := c.Write([]byte("x")); err != nil {
				return
			}
			time.Sleep(40 * time.Millisecond)
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	f := startTestFilter(t, FilterConfig{AllowLAN: true, ports: []int{port}, idle: 200 * time.Millisecond})
	p := sendToFilter(t, f, connectRequest(ln.Addr().String(), f.credentials()))
	_ = p.conn.SetDeadline(time.Now().Add(3 * time.Second))
	got, err := io.ReadAll(p.br)
	if err != nil || len(got) != 10 {
		t.Fatalf("a tunnel with traffic in one direction delivered %d of 10 bytes: %v", len(got), err)
	}
}

func TestStripHopByHopRemovesEveryStaticHeader(t *testing.T) {
	names := []string{"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade"}
	h := http.Header{"X-Kept": {"yes"}}
	for _, n := range names {
		h.Set(n, "v")
	}
	stripHopByHop(h)
	for _, n := range names {
		if h.Get(n) != "" {
			t.Errorf("%s survived", n)
		}
	}
	if h.Get("X-Kept") != "yes" {
		t.Error("an end-to-end header was removed")
	}
}

func TestFilterIdleTimeout(t *testing.T) {
	echo := newEchoTarget(t)
	f := startTestFilter(t, FilterConfig{AllowLAN: true, ports: []int{echo.port()}, idle: 200 * time.Millisecond})
	p := sendToFilter(t, f, connectRequest(echo.addr(), f.credentials()))
	_ = p.conn.SetDeadline(time.Now().Add(3 * time.Second))
	start := time.Now()
	if _, err := p.br.ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatalf("an idle tunnel ended with %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("the idle tunnel lasted %v", time.Since(start))
	}
	site := newHTTPTarget(t, nil)
	g := startTestFilter(t, FilterConfig{AllowLAN: true, ports: []int{site.port()}, idle: 200 * time.Millisecond})
	q := sendToFilter(t, g, getRequest("http://"+site.hostport()+"/", g.credentials()))
	_ = q.conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := q.br.ReadByte(); err == nil || strings.Contains(err.Error(), "timeout") {
		t.Fatalf("an idle keep-alive connection stayed open: %v", err)
	}
}

func TestFilterCloseEndsOpenTunnels(t *testing.T) {
	echo := newEchoTarget(t)
	f := startTestFilter(t, FilterConfig{AllowLAN: true, ports: []int{echo.port()}})
	p := sendToFilter(t, f, connectRequest(echo.addr(), f.credentials()))
	if _, err := io.WriteString(p.conn, "ping"); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(p.br, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("the tunnel didn't carry data: %q %v", buf, err)
	}
	closed := make(chan error, 1)
	go func() { closed <- f.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Close waited for an open tunnel")
	}
	_ = p.conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := p.br.ReadByte(); !errors.Is(err, io.EOF) && !isReset(err) {
		t.Fatalf("an open tunnel survived Close: %v", err)
	}
	echo.mu.Lock()
	upstream := echo.conns[0]
	echo.mu.Unlock()
	_ = upstream.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := upstream.Read(make([]byte, 1)); !errors.Is(err, io.EOF) && !isReset(err) {
		t.Fatalf("the upstream side of an open tunnel survived Close: %v", err)
	}
}

func isReset(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "reset") || strings.Contains(err.Error(), "closed"))
}

func mustAddrs(texts ...string) []netip.Addr {
	out := make([]netip.Addr, 0, len(texts))
	for _, text := range texts {
		out = append(out, netip.MustParseAddr(text))
	}
	return out
}

func TestFilterAnswersItsOwnAddressWithoutDialling(t *testing.T) {
	for name, cfg := range map[string]FilterConfig{"public": {}, "lan": {AllowLAN: true}} {
		t.Run(name, func(t *testing.T) {
			f := startTestFilter(t, cfg)
			if p := sendToFilter(t, f, getRequest("http://"+f.Addr()+"/", f.credentials())); p.status != http.StatusOK || p.body != "" {
				t.Fatalf("with the secret: %d %q", p.status, p.body)
			}
			if p := sendToFilter(t, f, getRequest("http://"+f.Addr()+"/", "")); p.status != http.StatusProxyAuthRequired {
				t.Fatalf("without the secret: %d", p.status)
			}
			if p := sendToFilter(t, f, connectRequest(f.Addr(), f.credentials())); p.status != http.StatusForbidden {
				t.Fatalf("a tunnel to the filter itself: %d", p.status)
			}
		})
	}
}

func rawOrigin(t *testing.T, serve func(conn net.Conn)) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				serve(c)
			}()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func readRequestHead(c net.Conn) bool {
	br := bufio.NewReader(c)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return false
		}
		if line == "\r\n" {
			return true
		}
	}
}

func askFilter(t *testing.T, f *Filter, request string) (net.Conn, *bufio.Reader) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", f.Addr(), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatal(err)
	}
	return conn, bufio.NewReader(conn)
}

func TestFilterDoesNotCompleteATruncatedResponse(t *testing.T) {
	port := rawOrigin(t, func(c net.Conn) {
		if !readRequestHead(c) {
			return
		}
		_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n5\r\nhello\r\n")
	})
	f := startTestFilter(t, FilterConfig{AllowLAN: true, ports: []int{port}})
	_, br := askFilter(t, f, getRequest(fmt.Sprintf("http://127.0.0.1:%d/", port), f.credentials()))
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the response reached the browser as %d", resp.StatusCode)
	}
	if _, err := io.ReadAll(resp.Body); err == nil {
		t.Fatal("a response the origin cut short reached the browser as complete")
	}
}

func TestFilterEndsAResponseThatStalls(t *testing.T) {
	port := rawOrigin(t, func(c net.Conn) {
		if !readRequestHead(c) {
			return
		}
		_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\nhello")
		time.Sleep(10 * time.Second)
	})
	f := startTestFilter(t, FilterConfig{AllowLAN: true, ports: []int{port}, idle: 200 * time.Millisecond})
	_, br := askFilter(t, f, getRequest(fmt.Sprintf("http://127.0.0.1:%d/", port), f.credentials()))
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the response reached the browser as %d", resp.StatusCode)
	}
	start := time.Now()
	if _, err := io.ReadAll(resp.Body); err == nil {
		t.Fatal("a stalled response was delivered as complete")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("a stalled response held the connection for %v", time.Since(start))
	}
}

func TestFilterEndsAnUploadThatStalls(t *testing.T) {
	port := rawOrigin(t, func(c net.Conn) { _, _ = io.Copy(io.Discard, c) })
	f := startTestFilter(t, FilterConfig{AllowLAN: true, ports: []int{port}, idle: 200 * time.Millisecond})
	target := fmt.Sprintf("http://127.0.0.1:%d/", port)
	conn, br := askFilter(t, f, "POST "+target+" HTTP/1.1\r\nHost: x\r\n"+proxyHeader(f.credentials())+"Content-Length: 100\r\n\r\nabcde")
	start := time.Now()
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodPost})
	if err == nil {
		_ = resp.Body.Close()
	}
	_ = conn.Close()
	if time.Since(start) > 2*time.Second {
		t.Fatalf("a stalled upload held the connection for %v (%v)", time.Since(start), err)
	}
}

func TestFilterServesOneRequestPerConnection(t *testing.T) {
	site := newHTTPTarget(t, nil)
	f := startTestFilter(t, FilterConfig{AllowLAN: true, ports: []int{site.port()}})
	target := "http://" + site.hostport() + "/"
	small := getRequest(target, f.credentials())
	big := getRequest(target, f.credentials(), "X-Pad:"+strings.Repeat(" ", filterMaxHeader+300)+"a\r\n")
	p := sendToFilter(t, f, small+big)
	if p.status != http.StatusOK {
		t.Fatalf("the first request: %d", p.status)
	}
	if resp, err := http.ReadResponse(p.br, &http.Request{Method: http.MethodGet}); err == nil {
		_ = resp.Body.Close()
		t.Fatalf("a second request on the same connection was answered with %d", resp.StatusCode)
	}
	if site.requests() != 1 {
		t.Fatalf("%d requests reached the origin", site.requests())
	}
}

func TestFilterReleasesAnUploadTheOriginAnsweredEarly(t *testing.T) {
	port := rawOrigin(t, func(c net.Conn) {
		_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
		time.Sleep(10 * time.Second)
	})
	f := startTestFilter(t, FilterConfig{AllowLAN: true, ports: []int{port}, idle: 200 * time.Millisecond})
	target := fmt.Sprintf("http://127.0.0.1:%d/", port)
	conn, br := askFilter(t, f, "POST "+target+" HTTP/1.1\r\nHost: x\r\n"+proxyHeader(f.credentials())+"Content-Length: 1000\r\n\r\nabcde")
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodPost})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	start := time.Now()
	_ = conn.SetReadDeadline(time.Now().Add(4 * time.Second))
	_, err = io.Copy(io.Discard, br)
	if time.Since(start) > 2*time.Second {
		t.Fatalf("the connection of a stalled upload stayed open for %v (%v)", time.Since(start), err)
	}
}

func TestFilterServesOnlyOneSmallRequestPerConnection(t *testing.T) {
	site := newHTTPTarget(t, nil)
	f := startTestFilter(t, FilterConfig{AllowLAN: true, ports: []int{site.port()}})
	target := "http://" + site.hostport() + "/"
	small := getRequest(target, f.credentials())
	p := sendToFilter(t, f, small+small)
	if p.status != http.StatusOK {
		t.Fatalf("the first request: %d", p.status)
	}
	if resp, err := http.ReadResponse(p.br, &http.Request{Method: http.MethodGet}); err == nil {
		_ = resp.Body.Close()
		t.Fatalf("a second request on the same connection was answered with %d", resp.StatusCode)
	}
	if site.requests() != 1 {
		t.Fatalf("%d requests reached the origin", site.requests())
	}
}

func TestFilterPreservesAnEmptyPost(t *testing.T) {
	port := rawOrigin(t, func(c net.Conn) {
		br := bufio.NewReader(c)
		chunked := false
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			if strings.HasPrefix(strings.ToLower(line), "transfer-encoding:") {
				chunked = true
			}
			if line == "\r\n" {
				break
			}
		}
		if chunked {
			_, _ = io.WriteString(c, "HTTP/1.1 411 Length Required\r\nContent-Length: 0\r\n\r\n")
			return
		}
		_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
	})
	f := startTestFilter(t, FilterConfig{AllowLAN: true, ports: []int{port}})
	target := fmt.Sprintf("http://127.0.0.1:%d/", port)
	p := sendToFilter(t, f, "POST "+target+" HTTP/1.1\r\nHost: x\r\n"+proxyHeader(f.credentials())+"Content-Length: 0\r\n\r\n")
	if p.status != http.StatusOK {
		t.Fatalf("an empty POST reached the origin with chunked framing: %d", p.status)
	}
}

func TestFilterCompletesAResponseWhileTheUploadIsActive(t *testing.T) {
	port := rawOrigin(t, func(c net.Conn) {
		br := bufio.NewReader(c)
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			if line == "\r\n" {
				break
			}
		}
		if _, err := br.ReadByte(); err != nil {
			return
		}
		_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n5\r\nhello\r\n")
		if _, err := io.ReadFull(br, make([]byte, 8)); err != nil {
			return
		}
		_, _ = io.WriteString(c, "0\r\n\r\n")
	})
	f := startTestFilter(t, FilterConfig{AllowLAN: true, ports: []int{port}, idle: 250 * time.Millisecond})
	target := fmt.Sprintf("http://127.0.0.1:%d/", port)
	conn, br := askFilter(t, f, "POST "+target+" HTTP/1.1\r\nHost: x\r\n"+proxyHeader(f.credentials())+"Content-Length: 9\r\n\r\na")
	for range 8 {
		time.Sleep(60 * time.Millisecond)
		if _, err := conn.Write([]byte("b")); err != nil {
			t.Fatal(err)
		}
	}
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodPost})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if string(body) != "hello" || err != nil {
		t.Fatalf("a complete response arrived as %q, %v", body, err)
	}
}

func TestFilterReleasesAClientThatStopsReading(t *testing.T) {
	chunk := make([]byte, 1<<20)
	site := newHTTPTarget(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/big" {
			return
		}
		for range 256 {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	})
	f := startTestFilter(t, FilterConfig{AllowLAN: true, ports: []int{site.port()}, idle: 200 * time.Millisecond, maxConns: 1})
	conn, err := net.DialTimeout("tcp", f.Addr(), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, getRequest("http://"+site.hostport()+"/big", f.credentials())); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond)
	p := sendToFilter(t, f, getRequest("http://"+site.hostport()+"/", f.credentials()))
	if p.status != http.StatusOK {
		t.Fatalf("a request after a client stopped reading: %d", p.status)
	}
}

func TestASecondCloseWaitsForTheFirstToFinish(t *testing.T) {
	f := startTestFilter(t, FilterConfig{})
	f.wg.Add(1)
	first, second := make(chan struct{}), make(chan struct{})
	go func() { _ = f.Close(); close(first) }()
	eventually(t, "the first close to begin", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.closed
	})
	go func() { _ = f.Close(); close(second) }()
	select {
	case <-second:
		t.Fatal("a second close returned while the first was still waiting for a handler")
	case <-time.After(200 * time.Millisecond):
	}
	f.wg.Done()
	for _, done := range []chan struct{}{first, second} {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("a close did not return once the handler ended")
		}
	}
}
