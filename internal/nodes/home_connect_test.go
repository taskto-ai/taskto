package nodes

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/nodeactivity"
)

const homeTestIdentity = "paired-identity"

type fakeHomeTimer struct {
	clock  *fakeHomeClock
	at     time.Time
	f      func()
	live   bool
	resets int
}

func (t *fakeHomeTimer) Reset(d time.Duration) bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	was := t.live
	t.at = t.clock.now.Add(d)
	t.live = true
	t.resets++
	return was
}

func (t *fakeHomeTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	was := t.live
	t.live = false
	return was
}

type fakeHomeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeHomeTimer
}

func newFakeHomeClock() *fakeHomeClock {
	return &fakeHomeClock{now: time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)}
}

func (c *fakeHomeClock) clock() homeClock {
	return homeClock{
		now: func() time.Time {
			c.mu.Lock()
			defer c.mu.Unlock()
			return c.now
		},
		afterFunc: func(d time.Duration, f func()) homeTimer {
			c.mu.Lock()
			defer c.mu.Unlock()
			t := &fakeHomeTimer{clock: c, at: c.now.Add(d), f: f, live: true}
			c.timers = append(c.timers, t)
			return t
		},
	}
}

func (c *fakeHomeClock) resets() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	total := 0
	for _, t := range c.timers {
		total += t.resets
	}
	return total
}

func (c *fakeHomeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	var due []func()
	for _, t := range c.timers {
		if t.live && !t.at.After(c.now) {
			t.live = false
			due = append(due, t.f)
		}
	}
	c.mu.Unlock()
	for _, f := range due {
		f()
	}
}

type homeOrigin struct {
	listener net.Listener
	accepted chan net.Conn
	mu       sync.Mutex
	all      []net.Conn
}

func startHomeOrigin(t *testing.T) *homeOrigin {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	o := &homeOrigin{listener: listener, accepted: make(chan net.Conn, 64)}
	t.Cleanup(func() {
		_ = listener.Close()
		o.mu.Lock()
		defer o.mu.Unlock()
		for _, c := range o.all {
			_ = c.Close()
		}
	})
	go func() {
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			o.mu.Lock()
			o.all = append(o.all, c)
			o.mu.Unlock()
			o.accepted <- c
		}
	}()
	return o
}

func (o *homeOrigin) port() int { return o.listener.Addr().(*net.TCPAddr).Port }

func (o *homeOrigin) target() string { return net.JoinHostPort("127.0.0.1", strconv.Itoa(o.port())) }

func (o *homeOrigin) next(t *testing.T) net.Conn {
	t.Helper()
	select {
	case c := <-o.accepted:
		t.Cleanup(func() { _ = c.Close() })
		return c
	case <-time.After(5 * time.Second):
		t.Fatal("the origin saw no connection")
		return nil
	}
}

func (o *homeOrigin) seesNothing(t *testing.T) {
	t.Helper()
	select {
	case <-o.accepted:
		t.Fatal("the origin saw a connection")
	case <-time.After(150 * time.Millisecond):
	}
}

func newTestHome(t *testing.T, settings homeConnectionSettings, origin *homeOrigin) *homeConnection {
	t.Helper()
	if origin != nil {
		settings.AllowPorts = append(settings.AllowPorts, origin.port())
	}
	h, err := newHomeConnection(homeTestIdentity, settings)
	if err != nil {
		t.Fatal(err)
	}
	if origin != nil {
		h.dialer = &egress.Dialer{Policy: egress.MustParse("public,127.0.0.1")}
	}
	return h
}

type homeLink struct {
	client *http.ClientConn
	gate   net.Conn
}

func startHomeLink(t *testing.T, handler http.Handler) homeLink {
	t.Helper()
	gate, node := tcpPair(t)
	go func() { _ = serveNodeLink(node, handler) }()
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	transport := &http.Transport{Protocols: protocols, DialContext: func(context.Context, string, string) (net.Conn, error) { return gate, nil }}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client, err := transport.NewClientConn(ctx, "http", "node:80")
	if err != nil {
		t.Fatal(err)
	}
	return homeLink{client: client, gate: gate}
}

type homeStream struct {
	status int
	body   io.ReadCloser
	send   *io.PipeWriter
}

func (l homeLink) connect(t *testing.T, target string, headers map[string]string) homeStream {
	t.Helper()
	pr, pw := io.Pipe()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodConnect, "http://"+target, pr)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(homeIdentityHeader, homeTestIdentity)
	for k, v := range headers {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	resp, err := l.client.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pw.Close(); _ = resp.Body.Close() })
	return homeStream{status: resp.StatusCode, body: resp.Body, send: pw}
}

func readN(t *testing.T, r io.Reader, n int) string {
	t.Helper()
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		t.Fatalf("read %d bytes: %v", n, err)
	}
	return string(buf)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestTheWorkerAPIDoesNotServeConnectUntilTheHandlerIsMounted(t *testing.T) {
	link := startNodeLink(t)
	for _, target := range []string{"example.com:443", "127.0.0.1:80", "node:80"} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodConnect, "http://"+target, strings.NewReader("x"))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set(homeIdentityHeader, homeTestIdentity)
		resp, err := link.client.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("CONNECT %s: status %d", target, resp.StatusCode)
		}
	}
}

func TestTheHomeConnectionAnswersOnlyConnect(t *testing.T) {
	h := newTestHome(t, homeConnectionSettings{}, nil)
	link := startHomeLink(t, h)
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodHead} {
		req, err := http.NewRequestWithContext(t.Context(), method, "http://node/health", strings.NewReader("body"))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := link.client.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != http.MethodConnect {
			t.Errorf("%s: status %d allow %q", method, resp.StatusCode, resp.Header.Get("Allow"))
		}
	}
}

func TestAConnectReachesAnAllowedOriginAndHalfClosesTowardsIt(t *testing.T) {
	origin := startHomeOrigin(t)
	h := newTestHome(t, homeConnectionSettings{}, origin)
	link := startHomeLink(t, h)
	stream := link.connect(t, origin.target(), nil)
	if stream.status != http.StatusOK {
		t.Fatalf("status %d", stream.status)
	}
	conn := origin.next(t)
	if _, err := stream.send.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	if got := readN(t, conn, 4); got != "ping" {
		t.Fatalf("origin read %q", got)
	}
	if _, err := conn.Write([]byte("pong")); err != nil {
		t.Fatal(err)
	}
	if got := readN(t, stream.body, 4); got != "pong" {
		t.Fatalf("client read %q", got)
	}
	_ = stream.send.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, err := conn.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("the origin should see the end of the client's side: %d %v", n, err)
	}
	if _, err := conn.Write([]byte("tail")); err != nil {
		t.Fatal(err)
	}
	if got := readN(t, stream.body, 4); got != "tail" {
		t.Fatalf("the origin's last bytes after the half-close: %q", got)
	}
	_ = conn.Close()
	rest, err := io.ReadAll(stream.body)
	if err != nil || len(rest) != 0 {
		t.Fatalf("the end of the origin's side: %q %v", rest, err)
	}
	waitFor(t, "the stream to be counted closed", func() bool { return h.counterSnapshot().Open == 0 })
	snap := h.counterSnapshot()
	if snap.Streams != 1 || snap.BytesToSite != 4 || snap.BytesFromSite != 8 {
		t.Fatalf("counters %+v", snap)
	}
	index := h.portIndex[origin.port()]
	if snap.PortStreams[index] != 1 || snap.PortBytesOut[index] != 4 || snap.PortBytesIn[index] != 8 {
		t.Fatalf("per-port counters %+v", snap)
	}
}

func TestTheDefaultPolicyRefusesEveryPrivateTargetAndMakesNoConnection(t *testing.T) {
	origin := startHomeOrigin(t)
	h, err := newHomeConnection(homeTestIdentity, homeConnectionSettings{AllowPorts: []int{origin.port()}})
	if err != nil {
		t.Fatal(err)
	}
	h.dialer.Resolve = func(_ context.Context, _, host string) ([]netip.Addr, error) {
		switch strings.TrimSuffix(host, ".") {
		case "localhost":
			return []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("::1")}, nil
		case "private.example":
			return []netip.Addr{netip.MustParseAddr("10.1.1.1")}, nil
		case "metadata.example":
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		case "wrapped.example":
			return []netip.Addr{netip.MustParseAddr("64:ff9b::7f00:1")}, nil
		}
		return nil, errors.New("unknown host")
	}
	link := startHomeLink(t, h)
	targets := []string{
		origin.target(), "127.0.0.2:443", "[::1]:443", "[::ffff:127.0.0.1]:443", "10.0.0.5:443", "172.16.0.1:443",
		"192.168.1.1:443", "169.254.169.254:80", "168.63.129.16:80", "100.64.0.1:443", "[fc00::1]:443", "[fd00:ec2::254]:80",
		"[fe80::1]:443", "[64:ff9b::7f00:1]:443", "[64:ff9b::a9fe:a9fe]:443", "[2002:a00:1::]:443", "0.0.0.0:80", "224.0.0.1:443",
		"localhost:443", "localhost.:443", "private.example:443", "metadata.example:80", "wrapped.example:443",
	}
	for _, target := range targets {
		if stream := link.connect(t, target, nil); stream.status != http.StatusForbidden {
			t.Errorf("%s: status %d, want 403", target, stream.status)
		}
	}
	origin.seesNothing(t)
	if snap := h.counterSnapshot(); snap.Streams != 0 || snap.RefusedPolicy != uint64(len(targets)) || snap.Open != 0 {
		t.Fatalf("counters %+v", snap)
	}
}

func TestAllowLANStillRefusesLoopbackMetadataCGNATAndThisComputer(t *testing.T) {
	lan := homeConnectionPolicy(true)
	for _, text := range []string{"10.1.2.3", "172.16.5.5", "172.31.255.1", "192.168.1.1", "fd12:3456::1", "8.8.8.8"} {
		if err := lan.CheckAddr(text, netip.MustParseAddr(text)); err != nil {
			t.Errorf("%s: %v", text, err)
		}
	}
	for _, text := range []string{"127.0.0.1", "::1", "169.254.169.254", "168.63.129.16", "100.64.0.1", "fd00:ec2::254", "fe80::1", "224.0.0.1", "ff02::1", "0.0.0.0", "64:ff9b::a00:1"} {
		if egress.Refusal(lan.CheckAddr(text, netip.MustParseAddr(text))) == nil {
			t.Errorf("%s: not refused with allow_lan", text)
		}
	}
	own, _ := net.InterfaceAddrs()
	for _, a := range own {
		ipnet, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		addr, _ := netip.AddrFromSlice(ipnet.IP)
		if egress.Refusal(lan.CheckAddr("self", addr)) == nil {
			t.Errorf("%s: an address of this computer was not refused with allow_lan", addr)
		}
	}
	if got := strings.Join(lan.Entries(), " "); got != "public 10.0.0.0/8 172.16.0.0/12 192.168.0.0/16 fc00::/7" {
		t.Errorf("allow_lan adds %q", got)
	}
	if got := strings.Join(homeConnectionPolicy(false).Entries(), " "); got != "public" {
		t.Errorf("the default policy is %q", got)
	}
	off := homeConnectionPolicy(false)
	for _, text := range []string{"10.1.2.3", "172.16.5.5", "192.168.1.1", "fd12:3456::1"} {
		if egress.Refusal(off.CheckAddr(text, netip.MustParseAddr(text))) == nil {
			t.Errorf("%s: not refused without allow_lan", text)
		}
	}
}

func TestAllowLANDoesNotLetALoopbackTargetThrough(t *testing.T) {
	origin := startHomeOrigin(t)
	h, err := newHomeConnection(homeTestIdentity, homeConnectionSettings{AllowLAN: true, AllowPorts: []int{origin.port()}})
	if err != nil {
		t.Fatal(err)
	}
	link := startHomeLink(t, h)
	if stream := link.connect(t, origin.target(), nil); stream.status != http.StatusForbidden {
		t.Fatalf("status %d", stream.status)
	}
	origin.seesNothing(t)
}

func TestPortsAreEightyAndFourFortyThreeUnlessTheFileWidensThem(t *testing.T) {
	var lookups int
	var mu sync.Mutex
	h, err := newHomeConnection(homeTestIdentity, homeConnectionSettings{AllowPorts: []int{8080}})
	if err != nil {
		t.Fatal(err)
	}
	h.dialer.Resolve = func(context.Context, string, string) ([]netip.Addr, error) {
		mu.Lock()
		defer mu.Unlock()
		lookups++
		return nil, errors.New("no such host")
	}
	link := startHomeLink(t, h)
	for _, port := range []string{"25", "22", "8081", "65535", "1"} {
		if stream := link.connect(t, "example.com:"+port, nil); stream.status != http.StatusForbidden {
			t.Errorf("port %s: status %d", port, stream.status)
		}
	}
	mu.Lock()
	refusedLookups := lookups
	mu.Unlock()
	if refusedLookups != 0 {
		t.Fatalf("a refused port still asked the resolver %d times", refusedLookups)
	}
	if snap := h.counterSnapshot(); snap.RefusedPort != 5 {
		t.Fatalf("counters %+v", snap)
	}
	for _, port := range []string{"80", "443", "8080"} {
		if stream := link.connect(t, "example.com:"+port, nil); stream.status != http.StatusBadGateway {
			t.Errorf("port %s: status %d, want it past the port check (502)", port, stream.status)
		}
	}
	if !reflect.DeepEqual(h.counterSnapshot().Ports, []int{80, 443, 8080}) {
		t.Fatalf("ports %v", h.counterSnapshot().Ports)
	}
}

func TestNothingFromTheServerCanLiftThePolicyOrTheIdentity(t *testing.T) {
	origin := startHomeOrigin(t)
	h, err := newHomeConnection(homeTestIdentity, homeConnectionSettings{AllowPorts: []int{origin.port()}})
	if err != nil {
		t.Fatal(err)
	}
	link := startHomeLink(t, h)
	hostile := map[string]string{
		"X-Taskto-Allow-Lan": "true", "X-Taskto-Allow-Ports": "25,22", "Allow-Lan": "1", "X-Allow-Lan": "1",
		"X-Forwarded-For": "8.8.8.8", "Proxy-Authorization": "Basic x", "X-Taskto-Policy": "any",
	}
	if stream := link.connect(t, origin.target(), hostile); stream.status != http.StatusForbidden {
		t.Fatalf("hostile headers lifted the policy: %d", stream.status)
	}
	if stream := link.connect(t, "example.com:25", hostile); stream.status != http.StatusForbidden {
		t.Fatalf("hostile headers lifted the ports: %d", stream.status)
	}
	for name, headers := range map[string]map[string]string{
		"another account": {homeIdentityHeader: "another-identity"},
		"missing":         {homeIdentityHeader: ""},
		"a prefix":        {homeIdentityHeader: "paired"},
		"a longer value":  {homeIdentityHeader: homeTestIdentity + "x"},
	} {
		if stream := link.connect(t, "example.com:443", headers); stream.status != http.StatusForbidden {
			t.Errorf("%s: status %d", name, stream.status)
		}
	}
	origin.seesNothing(t)
	if _, err := newHomeConnection("", homeConnectionSettings{}); err == nil {
		t.Fatal("a home connection with no identity was built")
	}
}

func TestTargetSyntaxIsStrict(t *testing.T) {
	good := map[string]string{
		"example.com:443": "example.com", "EXAMPLE.com:80": "EXAMPLE.com", "example.com.:443": "example.com.",
		"1.2.3.4:443": "1.2.3.4", "[2606:4700::1111]:443": "2606:4700::1111", "a_b.example:443": "a_b.example",
		"xn--bcher-kva.example:443": "xn--bcher-kva.example", strings.Repeat("a", 63) + ".example:443": strings.Repeat("a", 63) + ".example",
	}
	for authority, host := range good {
		got, _, ok := parseHomeTarget(authority)
		if !ok || got != host {
			t.Errorf("%q: %q %v", authority, got, ok)
		}
	}
	bad := []string{
		"", "example.com", "example.com:", ":443", "example.com:0", "example.com:65536", "example.com:0443", "example.com:+443",
		"example.com:-1", "example.com:44 3", "user@example.com:443", "example.com/path:443", "example.com?x:443", "exa mple.com:443",
		"[fe80::1%25eth0]:443", "[fe80::1%eth0]:443", "::1:443", "[::1]", "127.1:443", "0x7f.1:443", "0x7f.0x0.0x0.0x1:443",
		"2130706433:443", "017700000001:443", "example.com..:443", ".example.com:443", "example..com:443", "a b:443",
		strings.Repeat("a", 64) + ".example:443", strings.Repeat("a.", 127) + "a:443", "exa\x00mple.com:443", "exämple.com:443",
		"example.com:443 ", "[example.com]:443", "[1.2.3.4]:443", "[1.2.3.4]:443x", "example.1:443", "example.123:443",
	}
	for _, authority := range bad {
		if host, port, ok := parseHomeTarget(authority); ok {
			t.Errorf("%q was accepted as %q %d", authority, host, port)
		}
	}
}

func TestABadTargetIsAnswered400AndNothingIsDialled(t *testing.T) {
	var lookups int
	h := newTestHome(t, homeConnectionSettings{}, nil)
	h.dialer.Resolve = func(context.Context, string, string) ([]netip.Addr, error) {
		lookups++
		return nil, errors.New("no")
	}
	link := startHomeLink(t, h)
	for _, target := range []string{"example.com:0", "127.1:443", "example..com:443"} {
		if stream := link.connect(t, target, nil); stream.status != http.StatusBadRequest {
			t.Errorf("%s: status %d", target, stream.status)
		}
	}
	if lookups != 0 {
		t.Fatalf("%d lookups for bad targets", lookups)
	}
}

func TestTheThirtyThirdConcurrentStreamIsRefusedAndCounted(t *testing.T) {
	origin := startHomeOrigin(t)
	h := newTestHome(t, homeConnectionSettings{}, origin)
	link := startHomeLink(t, h)
	var streams []homeStream
	for range 32 {
		stream := link.connect(t, origin.target(), nil)
		if stream.status != http.StatusOK {
			t.Fatalf("status %d", stream.status)
		}
		streams = append(streams, stream)
	}
	if got := h.counterSnapshot().Open; got != 32 {
		t.Fatalf("open %d", got)
	}
	if over := link.connect(t, origin.target(), nil); over.status != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", over.status)
	}
	snap := h.counterSnapshot()
	if snap.RefusedLimit != 1 || snap.Open != 32 {
		t.Fatalf("counters %+v", snap)
	}
	_ = streams[0].send.Close()
	first := origin.next(t)
	_ = first.Close()
	waitFor(t, "a slot to free", func() bool { return h.counterSnapshot().Open < 32 })
	if again := link.connect(t, origin.target(), nil); again.status != http.StatusOK {
		t.Fatalf("after a slot freed: %d", again.status)
	}
}

func TestTheNewStreamRateIsABucketOfFortyRefilledTwentyPerSecond(t *testing.T) {
	clock := newFakeHomeClock()
	var b homeBucket
	now := clock.clock().now
	for i := range 40 {
		if !b.take(now()) {
			t.Fatalf("take %d refused inside the burst", i)
		}
	}
	if b.take(now()) {
		t.Fatal("take beyond the burst allowed")
	}
	clock.advance(50 * time.Millisecond)
	if !b.take(now()) || b.take(now()) {
		t.Fatal("one token should have refilled in 50 ms, and only one")
	}
	clock.advance(time.Hour)
	for i := range 40 {
		if !b.take(now()) {
			t.Fatalf("take %d after a long rest refused", i)
		}
	}
	if b.take(now()) {
		t.Fatal("the bucket grew past its burst")
	}
}

func TestTheHandlerRefusesStreamsOverTheRateWithoutDialling(t *testing.T) {
	clock := newFakeHomeClock()
	h := newTestHome(t, homeConnectionSettings{}, nil)
	h.clock = clock.clock()
	var lookups int
	var mu sync.Mutex
	h.dialer.Resolve = func(context.Context, string, string) ([]netip.Addr, error) {
		mu.Lock()
		lookups++
		mu.Unlock()
		return nil, errors.New("no")
	}
	link := startHomeLink(t, h)
	for range 40 {
		if stream := link.connect(t, "example.com:443", nil); stream.status != http.StatusBadGateway {
			t.Fatalf("status %d", stream.status)
		}
	}
	if stream := link.connect(t, "example.com:443", nil); stream.status != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", stream.status)
	}
	mu.Lock()
	defer mu.Unlock()
	if lookups != 40 || h.counterSnapshot().RefusedLimit != 1 {
		t.Fatalf("lookups %d, counters %+v", lookups, h.counterSnapshot())
	}
}

func TestAnIdleStreamIsClosedAfterFiveMinutesAndTrafficKeepsItOpen(t *testing.T) {
	origin := startHomeOrigin(t)
	h := newTestHome(t, homeConnectionSettings{}, origin)
	clock := newFakeHomeClock()
	h.clock = clock.clock()
	link := startHomeLink(t, h)
	stream := link.connect(t, origin.target(), nil)
	conn := origin.next(t)
	for i := range 3 {
		clock.advance(homeIdleTimeout - time.Second)
		if _, err := stream.send.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
		if got := readN(t, conn, 1); got != "x" {
			t.Fatalf("read %q", got)
		}
		waitFor(t, "the upload to reset the idle timer", func() bool { return clock.resets() == 2*i+1 })
		clock.advance(homeIdleTimeout - time.Second)
		if _, err := conn.Write([]byte("y")); err != nil {
			t.Fatal(err)
		}
		if got := readN(t, stream.body, 1); got != "y" {
			t.Fatalf("read %q", got)
		}
		waitFor(t, "the download to reset the idle timer", func() bool { return clock.resets() == 2*i+2 })
	}
	clock.advance(homeIdleTimeout)
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("the origin's side should be closed: %v", err)
	}
	if _, err := io.ReadAll(stream.body); err != nil {
		t.Fatalf("the client's side should end cleanly or reset: %v", err)
	}
	waitFor(t, "the stream to be counted closed", func() bool { return h.counterSnapshot().Open == 0 })
}

func TestAStalledResolverEndsAtTheDialTimeout(t *testing.T) {
	if homeDialTimeout != 15*time.Second || homeIdleTimeout != 5*time.Minute {
		t.Fatal("the documented limits changed")
	}
	h := newTestHome(t, homeConnectionSettings{}, nil)
	if h.dialTimeout != 15*time.Second {
		t.Fatalf("the dial limit of a new handler is %v", h.dialTimeout)
	}
	h.dialTimeout = 150 * time.Millisecond
	h.dialer.Resolve = func(ctx context.Context, _, _ string) ([]netip.Addr, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	link := startHomeLink(t, h)
	start := time.Now()
	stream := link.connect(t, "example.com:443", nil)
	if stream.status != http.StatusBadGateway {
		t.Fatalf("status %d", stream.status)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("took %v", time.Since(start))
	}
	if h.dialer.Timeout != homeDialTimeout {
		t.Fatalf("per attempt timeout %v", h.dialer.Timeout)
	}
}

func TestADroppedTunnelClosesBothSidesOfEveryStream(t *testing.T) {
	origin := startHomeOrigin(t)
	h := newTestHome(t, homeConnectionSettings{}, origin)
	link := startHomeLink(t, h)
	var conns []net.Conn
	for range 3 {
		stream := link.connect(t, origin.target(), nil)
		if stream.status != http.StatusOK {
			t.Fatalf("status %d", stream.status)
		}
		conns = append(conns, origin.next(t))
	}
	_ = link.gate.Close()
	for _, conn := range conns {
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		if _, err := conn.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("the origin's connection should close: %v", err)
		}
	}
	waitFor(t, "every stream to be counted closed", func() bool { return h.counterSnapshot().Open == 0 })
}

func TestAClientThatNeverReadsDoesNotHoldAStreamForever(t *testing.T) {
	origin := startHomeOrigin(t)
	h := newTestHome(t, homeConnectionSettings{}, origin)
	h.idle = 300 * time.Millisecond
	link := startHomeLink(t, h)
	stream := link.connect(t, origin.target(), nil)
	conn := origin.next(t)
	go func() { _, _ = conn.Write(bytes.Repeat([]byte("z"), 8<<20)) }()
	_ = stream
	waitFor(t, "the stalled stream to end", func() bool { return h.counterSnapshot().Open == 0 })
}

func TestTheHomeConnectionKeepsOnlyCounters(t *testing.T) {
	typ := reflect.TypeFor[homeCounterSnapshot]()
	for i := range typ.NumField() {
		kind := typ.Field(i).Type.Kind()
		elem := kind
		if kind == reflect.Slice {
			elem = typ.Field(i).Type.Elem().Kind()
		}
		if elem != reflect.Uint64 && elem != reflect.Int {
			t.Errorf("field %s is %s, not a number", typ.Field(i).Name, typ.Field(i).Type)
		}
	}
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	state := t.TempDir()
	if err := os.WriteFile(state+"/"+homeConnectionFile, []byte(`{"allow_lan":false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	origin := startHomeOrigin(t)
	h := newTestHome(t, homeConnectionSettings{}, origin)
	h.dialer.Resolve = func(_ context.Context, _, host string) ([]netip.Addr, error) {
		if host == "canary-host.example" {
			return []netip.Addr{netip.MustParseAddr("10.9.8.7")}, nil
		}
		return nil, errors.New("lookup of canary-other.example failed")
	}
	link := startHomeLink(t, h)
	var bodies []string
	for _, target := range []string{"canary-host.example:443", "canary-other.example:443", "10.9.8.6:443", "canary-host.example:25", "canary.example:0"} {
		stream := link.connect(t, target, nil)
		data, _ := io.ReadAll(stream.body)
		bodies = append(bodies, string(data))
	}
	stream := link.connect(t, origin.target(), nil)
	conn := origin.next(t)
	_, _ = stream.send.Write([]byte("canary-plaintext"))
	_ = readN(t, conn, len("canary-plaintext"))
	_ = conn.Close()
	for _, forbidden := range []string{"canary", "10.9.8", "127.0.0.1", strconv.Itoa(origin.port())} {
		if strings.Contains(logs.String(), forbidden) {
			t.Errorf("a log holds %q: %s", forbidden, logs.String())
		}
		for _, body := range bodies {
			if strings.Contains(body, forbidden) {
				t.Errorf("a reply holds %q: %s", forbidden, body)
			}
		}
	}
	entries, err := os.ReadDir(state)
	if err != nil || len(entries) != 1 || entries[0].Name() != homeConnectionFile {
		t.Fatalf("the state directory changed: %v %v", entries, err)
	}
}

type watchedBody struct {
	io.ReadCloser
	closed  atomic.Bool
	reading atomic.Int32
	entered chan struct{}
	once    sync.Once
}

func (b *watchedBody) Read(p []byte) (int, error) {
	b.reading.Add(1)
	b.once.Do(func() { close(b.entered) })
	defer b.reading.Add(-1)
	n, err := b.ReadCloser.Read(p)
	if b.closed.Load() {
		time.Sleep(200 * time.Millisecond)
	}
	return n, err
}

func (b *watchedBody) Close() error {
	b.closed.Store(true)
	return b.ReadCloser.Close()
}

func TestWhenTheSiteEndsBothCopiesEndAndAreJoinedBeforeTheHandlerReturns(t *testing.T) {
	origin := startHomeOrigin(t)
	h := newTestHome(t, homeConnectionSettings{}, origin)
	type outcome struct{ closed, reading bool }
	returned := make(chan outcome, 1)
	made := make(chan *watchedBody, 1)
	link := startHomeLink(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := &watchedBody{ReadCloser: r.Body, entered: make(chan struct{})}
		made <- body
		r.Body = body
		h.ServeHTTP(w, r)
		returned <- outcome{closed: body.closed.Load(), reading: body.reading.Load() != 0}
	}))
	stream := link.connect(t, origin.target(), nil)
	if stream.status != http.StatusOK {
		t.Fatalf("status %d", stream.status)
	}
	conn := origin.next(t)
	select {
	case body := <-made:
		select {
		case <-body.entered:
		case <-time.After(5 * time.Second):
			t.Fatal("the upload copy never started reading")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the handler never ran")
	}
	_ = conn.Close()
	select {
	case got := <-returned:
		if !got.closed {
			t.Error("the request body was not closed")
		}
		if got.reading {
			t.Error("the handler returned while the upload copy was still running")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the handler did not return after the site closed")
	}
}

func TestADroppedTunnelAfterTheClientFinishedSendingClosesTheSite(t *testing.T) {
	origin := startHomeOrigin(t)
	h := newTestHome(t, homeConnectionSettings{}, origin)
	link := startHomeLink(t, h)
	stream := link.connect(t, origin.target(), nil)
	if stream.status != http.StatusOK {
		t.Fatalf("status %d", stream.status)
	}
	conn := origin.next(t)
	_ = stream.send.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, err := conn.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("the origin should see the end of the client's side: %d %v", n, err)
	}
	_ = link.gate.Close()
	waitFor(t, "the stream to be counted closed after the tunnel dropped", func() bool { return h.counterSnapshot().Open == 0 })
}

func TestAQuietDownloadSideDoesNotEndAnActiveUpload(t *testing.T) {
	origin := startHomeOrigin(t)
	h := newTestHome(t, homeConnectionSettings{}, origin)
	h.idle = 400 * time.Millisecond
	link := startHomeLink(t, h)
	stream := link.connect(t, origin.target(), nil)
	conn := origin.next(t)
	if _, err := conn.Write([]byte("a")); err != nil {
		t.Fatal(err)
	}
	if got := readN(t, stream.body, 1); got != "a" {
		t.Fatalf("client read %q", got)
	}
	for i := range 8 {
		time.Sleep(150 * time.Millisecond)
		if _, err := stream.send.Write([]byte("x")); err != nil {
			t.Fatalf("upload %d: %v", i, err)
		}
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		if got := readN(t, conn, 1); got != "x" {
			t.Fatalf("origin read %q", got)
		}
	}
}

func TestAPausedComputerOpensNoHomeConnectionAndKeepsTheOneThatIsOpen(t *testing.T) {
	origin := startHomeOrigin(t)
	h := newTestHome(t, homeConnectionSettings{}, origin)
	var paused atomic.Bool
	h.hold = nodeactivity.Paused.While(paused.Load)
	link := startHomeLink(t, h.wrap(http.NotFoundHandler()))
	open := link.connect(t, origin.target(), nil)
	if open.status != http.StatusOK {
		t.Fatalf("before the pause: %d", open.status)
	}
	site := origin.next(t)
	paused.Store(true)
	if refused := link.connect(t, origin.target(), nil); refused.status != http.StatusForbidden {
		t.Fatalf("a connection was opened on a paused computer: %d", refused.status)
	}
	origin.seesNothing(t)
	if _, err := site.Write([]byte("still")); err != nil {
		t.Fatal(err)
	}
	if got := readN(t, open.body, 5); got != "still" {
		t.Fatalf("%q", got)
	}
}
