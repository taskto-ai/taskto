package nodes

import (
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/egress"
)

type fakeRequest struct {
	method, path, query, authorization, ticket, cookie, contentType string
	origin                                                          []string
	body                                                            string
}

type probeResult struct {
	status int
	body   []byte
	err    error
}

type fakeServer struct {
	t          *testing.T
	registry   *Registry
	credential string
	connect    func(attempt int) (int, string)
	stall      func(attempt int) bool
	media      string
	mode       string
	server     *httptest.Server

	mu        sync.Mutex
	requests  []fakeRequest
	attempts  int
	tunnels   int
	dropFirst int
	probes    chan probeResult
	gone      chan struct{}
	goneOnce  sync.Once
	holders   chan struct{}
}

type watchedConn struct {
	net.Conn
	gone func()
}

func (c watchedConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if err != nil {
		c.gone()
	}
	return n, err
}

func newFakeServer(t *testing.T, tlsServer bool) *fakeServer {
	t.Helper()
	f := &fakeServer{t: t, registry: NewRegistry(), credential: testCredential(), mode: "probe", probes: make(chan probeResult, 8), gone: make(chan struct{}), holders: make(chan struct{})}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /node/connect", f.handleConnect)
	mux.HandleFunc("GET /node/tunnel", f.handleTunnel)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { f.record(r, ""); http.NotFound(w, r) })
	if tlsServer {
		f.server = httptest.NewTLSServer(mux)
	} else {
		f.server = httptest.NewServer(mux)
	}
	t.Cleanup(func() { close(f.holders); f.server.Close(); _ = f.registry.Close() })
	return f
}

func (f *fakeServer) record(r *http.Request, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, fakeRequest{
		method: r.Method, path: r.URL.Path, query: r.URL.RawQuery,
		authorization: r.Header.Get("Authorization"), ticket: r.Header.Get("X-Taskto-Tunnel-Ticket"),
		cookie: r.Header.Get("Cookie"), contentType: r.Header.Get("Content-Type"), origin: r.Header.Values("Origin"), body: body,
	})
}

func (f *fakeServer) seen() []fakeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeRequest(nil), f.requests...)
}

func (f *fakeServer) authorized(r *http.Request) bool {
	return r.Header.Get("Authorization") == "Bearer "+f.credential
}

func (f *fakeServer) handleConnect(w http.ResponseWriter, r *http.Request) {
	data, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
	f.record(r, string(data))
	f.mu.Lock()
	f.attempts++
	attempt := f.attempts
	f.mu.Unlock()
	if !f.authorized(r) {
		http.NotFound(w, r)
		return
	}
	if f.stall != nil && f.stall(attempt) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		return
	}
	if f.connect != nil {
		if status, body := f.connect(attempt); status != http.StatusCreated {
			if body != "" {
				w.Header().Set("Content-Type", cmp.Or(f.media, "application/json"))
			}
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
			return
		} else if body != "" {
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, body)
			return
		}
	}
	_, ticket, err := f.registry.Reserve(1, 1, f.registry.Current(1))
	if err != nil {
		http.Error(w, "busy", http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]string{"ticket": ticket})
}

func (f *fakeServer) handleTunnel(w http.ResponseWriter, r *http.Request) {
	f.record(r, "")
	reservation := f.registry.Claim(1, r.Header.Get("X-Taskto-Tunnel-Ticket"))
	if !f.authorized(r) || reservation == nil || len(r.Header.Values("Origin")) != 1 || r.Header.Values("Origin")[0] != "" || r.Header.Get("Cookie") != "" {
		http.NotFound(w, r)
		return
	}
	websocket.Server{
		Handshake: func(*websocket.Config, *http.Request) error { return nil },
		Handler: func(ws *websocket.Conn) {
			mine := make(chan struct{})
			var mineOnce sync.Once
			conn := watchedConn{Conn: newTunnelConn(ws), gone: func() {
				mineOnce.Do(func() { close(mine) })
				f.goneOnce.Do(func() { close(f.gone) })
			}}
			if !reservation.Join(conn) {
				return
			}
			f.mu.Lock()
			f.tunnels++
			number := f.tunnels
			f.mu.Unlock()
			switch f.mode {
			case "probe":
				f.probe(conn)
				if number <= f.dropFirst {
					return
				}
			case "silent":
				_, _ = io.Copy(io.Discard, conn)
			case "close":
				return
			}
			select {
			case <-f.holders:
			case <-mine:
			}
		},
	}.ServeHTTP(w, r)
}

func (f *fakeServer) probe(conn net.Conn) {
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	transport := &http.Transport{Protocols: protocols, DialContext: func(context.Context, string, string) (net.Conn, error) { return conn, nil }}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, err := transport.NewClientConn(ctx, "http", "node:80")
	if err != nil {
		f.probes <- probeResult{err: err}
		return
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://node/health", nil)
	req.Header.Set(IdentityHeader, testAccount.Identity)
	resp, err := client.RoundTrip(req)
	if err != nil {
		f.probes <- probeResult{err: err}
		return
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	f.probes <- probeResult{status: resp.StatusCode, body: body, err: err}
}

func (f *fakeServer) waitProbe() probeResult {
	f.t.Helper()
	select {
	case result := <-f.probes:
		return result
	case <-time.After(10 * time.Second):
		f.t.Fatal("the server never reached the node through the tunnel")
		return probeResult{}
	}
}

func (f *fakeServer) record0() gateRecord {
	return gateRecord{credential: f.credential, server: f.server.URL, account: testAccount}
}

type sleeps struct {
	mu     sync.Mutex
	list   []time.Duration
	cancel context.CancelFunc
	after  int
	hold   chan struct{}
}

func (s *sleeps) sleep(ctx context.Context, d time.Duration) {
	s.mu.Lock()
	s.list = append(s.list, d)
	stop := s.after > 0 && len(s.list) >= s.after
	s.mu.Unlock()
	if stop {
		s.cancel()
		return
	}
	if s.hold != nil {
		select {
		case <-s.hold:
		case <-ctx.Done():
		}
		return
	}
	runtime := time.NewTimer(time.Millisecond)
	defer runtime.Stop()
	select {
	case <-runtime.C:
	case <-ctx.Done():
	}
}

func (s *sleeps) durations() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Duration(nil), s.list...)
}

type reports struct {
	mu   sync.Mutex
	list []string
}

func (r *reports) add(message string) {
	r.mu.Lock()
	r.list = append(r.list, message)
	r.mu.Unlock()
}

func (r *reports) all() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.list...)
}

type gateRun struct {
	tunnel gateTunnel
	node   net.Conn
	peer   net.Conn
	ctx    context.Context
	cancel context.CancelFunc
	sleeps *sleeps
	report *reports
	ended  chan error
}

func startGate(t *testing.T, load func() (gateRecord, recordState), idle time.Duration, endpoint tunnelEndpoint) *gateRun {
	t.Helper()
	peer, node := tcpPair(t)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	g := &gateRun{node: node, peer: peer, ctx: ctx, cancel: cancel, sleeps: &sleeps{cancel: cancel}, report: &reports{}, ended: make(chan error, 1)}
	g.tunnel = gateTunnel{load: load, dial: endpoint.dial, sleep: g.sleeps.sleep, jitter: func(d time.Duration) time.Duration { return d }, report: g.report.add, idle: idle}
	return g
}

func (g *gateRun) start() {
	go func() { g.ended <- g.tunnel.run(g.ctx, g.peer) }()
}

func (g *gateRun) serveNode() chan error {
	ended := make(chan error, 1)
	go func() { ended <- serveNodeWithPin(g.node) }()
	return ended
}

func (g *gateRun) waitEnd(t *testing.T) error {
	t.Helper()
	select {
	case err := <-g.ended:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("the gate did not end")
		return nil
	}
}

func always(record gateRecord) func() (gateRecord, recordState) {
	return func() (gateRecord, recordState) { return record, recordPaired }
}

func TestTheGateCarriesTheServersProbeToTheNodeAndSendsTheCredentialOnlyInHeaders(t *testing.T) {
	f := newFakeServer(t, false)
	g := startGate(t, always(f.record0()), tunnelIdleLimit, productionTunnelEndpoint())
	nodeEnded := g.serveNode()
	g.start()
	result := f.waitProbe()
	var health cliworker.NodeHealth
	if result.err != nil || result.status != http.StatusOK || json.Unmarshal(result.body, &health) != nil || health.Protocol != pairProtocol {
		t.Fatalf("the probe through the gate: %+v", result)
	}
	requests := f.seen()
	if len(requests) != 2 || requests[0].method != "POST" || requests[0].path != "/node/connect" || requests[1].method != "GET" || requests[1].path != "/node/tunnel" {
		t.Fatalf("the gate's requests: %+v", requests)
	}
	for _, r := range requests {
		if r.authorization != "Bearer "+f.credential || r.cookie != "" || r.query != "" {
			t.Errorf("request %s %s: %+v", r.method, r.path, r)
		}
		if strings.Contains(r.body, f.credential) || strings.Contains(r.query, f.credential) {
			t.Errorf("the credential is outside the header of %s", r.path)
		}
	}
	if len(requests[1].origin) != 1 || requests[1].origin[0] != "" || len(requests[1].ticket) != tunnelTicketLength {
		t.Errorf("the upgrade: origin %q ticket %q", requests[1].origin, requests[1].ticket)
	}
	if requests[0].contentType != "application/json" || !strings.Contains(requests[0].body, `"protocol":1`) {
		t.Errorf("the registration: %+v", requests[0])
	}
	g.cancel()
	_ = g.waitEnd(t)
	select {
	case err := <-nodeEnded:
		_ = err
	case <-time.After(5 * time.Second):
		t.Fatal("the node outlived the gate's end")
	}
}

func TestTheGateRetriesEveryRefusalWithAGrowingCappedWaitAndConnectsOnTheSameLifecycle(t *testing.T) {
	f := newFakeServer(t, false)
	statuses := []int{http.StatusNotFound, http.StatusConflict, http.StatusInternalServerError, http.StatusServiceUnavailable, http.StatusNotFound, http.StatusNotFound, http.StatusNotFound, http.StatusNotFound, http.StatusNotFound}
	f.connect = func(attempt int) (int, string) {
		if attempt <= len(statuses) {
			return statuses[attempt-1], ""
		}
		return http.StatusCreated, ""
	}
	g := startGate(t, always(f.record0()), tunnelIdleLimit, productionTunnelEndpoint())
	g.tunnel.jitter = func(d time.Duration) time.Duration { return d - time.Millisecond }
	g.serveNode()
	g.start()
	if result := f.waitProbe(); result.err != nil || result.status != http.StatusOK {
		t.Fatalf("%+v", result)
	}
	got := g.sleeps.durations()
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 32 * time.Second, time.Minute, time.Minute, time.Minute}
	for i := range want {
		want[i] -= time.Millisecond
	}
	if len(got) != len(want) {
		t.Fatalf("waits %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("waits %v, want %v", got, want)
		}
	}
	if len(g.report.all()) != 0 {
		t.Fatalf("a refusal that is retried was reported: %v", g.report.all())
	}
}

func TestTheJitterNeverExceedsTheBackoffAndKeepsMostOfIt(t *testing.T) {
	for _, d := range []time.Duration{time.Second, 7 * time.Second, tunnelBackoffMax} {
		seen := map[time.Duration]bool{}
		for range 500 {
			got := tunnelJitter(d)
			if got > d || got < d-d/5 {
				t.Fatalf("%v became %v", d, got)
			}
			seen[got] = true
		}
		if len(seen) < 100 {
			t.Fatalf("%v gave only %d different waits in 500 draws", d, len(seen))
		}
	}
}

func TestAProtocolRefusalStopsDialingForTheLifecycleAndSaysSoOnce(t *testing.T) {
	f := newFakeServer(t, false)
	f.connect = func(int) (int, string) { return http.StatusUpgradeRequired, "" }
	g := startGate(t, always(f.record0()), tunnelIdleLimit, productionTunnelEndpoint())
	g.start()
	deadline := time.Now().Add(5 * time.Second)
	for len(g.report.all()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	f.mu.Lock()
	attempts := f.attempts
	f.mu.Unlock()
	if attempts != 1 || len(g.report.all()) != 1 || len(g.sleeps.durations()) != 0 {
		t.Fatalf("attempts %d, reports %v, waits %v", attempts, g.report.all(), g.sleeps.durations())
	}
	g.cancel()
	if err := g.waitEnd(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

func TestAnUnusableRecordIsNeverDialedAndAHeldGateConnectsOnceItIsPaired(t *testing.T) {
	f := newFakeServer(t, false)
	var mu sync.Mutex
	state := recordUnknown
	load := func() (gateRecord, recordState) {
		mu.Lock()
		defer mu.Unlock()
		if state == recordPaired {
			return f.record0(), recordPaired
		}
		return gateRecord{credential: f.credential, server: f.server.URL, account: testAccount}, state
	}
	set := func(s recordState) { mu.Lock(); state = s; mu.Unlock() }
	g := startGate(t, load, tunnelIdleLimit, productionTunnelEndpoint())
	g.serveNode()
	g.start()
	deadline := time.Now().Add(5 * time.Second)
	for len(g.report.all()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	if len(f.seen()) != 0 || len(g.report.all()) != 1 {
		t.Fatalf("an unusable record was dialed: %+v, reports %v", f.seen(), g.report.all())
	}
	g.cancel()
	if err := g.waitEnd(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}

	f2 := newFakeServer(t, false)
	set(recordUnpaired)
	load2 := func() (gateRecord, recordState) {
		mu.Lock()
		defer mu.Unlock()
		if state == recordPaired {
			return f2.record0(), recordPaired
		}
		return gateRecord{}, state
	}
	g2 := startGate(t, load2, tunnelIdleLimit, productionTunnelEndpoint())
	g2.serveNode()
	g2.start()
	for _, s := range []recordState{recordUnpaired, recordBusy} {
		set(s)
		time.Sleep(100 * time.Millisecond)
	}
	if len(f2.seen()) != 0 {
		t.Fatalf("dialed before pairing: %+v", f2.seen())
	}
	set(recordPaired)
	if result := f2.waitProbe(); result.err != nil || result.status != http.StatusOK {
		t.Fatalf("the held gate did not connect on the same lifecycle: %+v", result)
	}
	for _, d := range g2.sleeps.durations() {
		if d != tunnelPollInterval {
			t.Fatalf("a held gate waited %v", d)
		}
	}
}

func TestAValidTicketAnsweredWithAnyStatusButCreatedIsRefused(t *testing.T) {
	ticket := strings.Repeat("a", tunnelTicketLength)
	for _, status := range []int{http.StatusOK, http.StatusAccepted, http.StatusNoContent} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"ticket":"`+ticket+`"}`)
		}))
		got, _, err := registerTunnel(t.Context(), pairLoopbackClient, gateRecord{credential: testCredential(), server: server.URL, account: testAccount})
		server.Close()
		if got != "" || !errors.Is(err, errTunnelRefused) {
			t.Fatalf("status %d: %q %v", status, got, err)
		}
	}
}

func TestAServerReplyThatIsNotAWellFormedTicketIsNeverUsed(t *testing.T) {
	ticket := strings.Repeat("a", tunnelTicketLength)
	for name, body := range map[string]string{
		"empty":         "",
		"not json":      "ticket",
		"short ticket":  `{"ticket":"abc"}`,
		"long ticket":   `{"ticket":"` + ticket + `a"}`,
		"unknown field": `{"ticket":"` + ticket + `","node":1}`,
		"trailing data": `{"ticket":"` + ticket + `"}{}`,
		"oversized":     `{"ticket":"` + ticket + `"}` + strings.Repeat(" ", tunnelReplyLimit),
		"array":         `["` + ticket + `"]`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeServer(t, false)
			f.connect = func(int) (int, string) { return http.StatusCreated, body + " " }
			_, _, err := registerTunnel(t.Context(), pairLoopbackClient, f.record0())
			if !errors.Is(err, errTunnelReply) {
				t.Fatalf("got %v", err)
			}
			if len(f.seen()) != 1 {
				t.Fatalf("requests: %+v", f.seen())
			}
		})
	}
	f := newFakeServer(t, false)
	f.connect = func(int) (int, string) { return http.StatusCreated, `{"ticket":"` + ticket + `"}` }
	if got, _, err := registerTunnel(t.Context(), pairLoopbackClient, f.record0()); err != nil || got != ticket {
		t.Fatalf("a good reply: %q %v", got, err)
	}
}

func (f *fakeServer) waitTunnels(t *testing.T, count int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		n := f.tunnels
		f.mu.Unlock()
		if n >= count {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("the server never saw %d tunnels", count)
}

func TestATunnelThatCarriesNothingIsDroppedAfterTheIdleLimitAndOnlyTheTunnelEnds(t *testing.T) {
	f := newFakeServer(t, false)
	f.mode = "silent"
	g := startGate(t, always(f.record0()), 300*time.Millisecond, productionTunnelEndpoint())
	nodeEnded := g.serveNode()
	g.start()
	f.waitTunnels(t, 2)
	select {
	case err := <-g.ended:
		t.Fatalf("the gate ended with a tunnel: %v", err)
	case err := <-nodeEnded:
		t.Fatalf("the node ended with a tunnel: %v", err)
	default:
	}
	g.cancel()
	if err := g.waitEnd(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	select {
	case err := <-nodeEnded:
		_ = err
	case <-time.After(5 * time.Second):
		t.Fatal("the node outlived the gate's end")
	}
}

func TestAServerThatClosesTheTunnelEndsNeitherTheGateNorTheNodeButTheNodesEndOfTheLinkEndsTheGate(t *testing.T) {
	t.Run("the server closes", func(t *testing.T) {
		f := newFakeServer(t, false)
		f.mode = "close"
		g := startGate(t, always(f.record0()), tunnelIdleLimit, productionTunnelEndpoint())
		nodeEnded := g.serveNode()
		g.start()
		f.waitTunnels(t, 2)
		select {
		case err := <-g.ended:
			t.Fatalf("the gate ended: %v", err)
		case err := <-nodeEnded:
			t.Fatalf("the node ended: %v", err)
		default:
		}
	})
	t.Run("the node closes", func(t *testing.T) {
		f := newFakeServer(t, false)
		f.mode = "silent"
		g := startGate(t, always(f.record0()), tunnelIdleLimit, productionTunnelEndpoint())
		g.start()
		f.waitTunnels(t, 1)
		_ = g.node.Close()
		if err := g.waitEnd(t); err == nil || errors.Is(err, context.Canceled) {
			t.Fatalf("got %v", err)
		}
		select {
		case <-f.gone:
		case <-time.After(3 * time.Second):
			t.Fatal("the server's end of the tunnel was left open")
		}
	})
}

func TestTheGateDialsNothingForAnAddressItMustNotUse(t *testing.T) {
	f := newFakeServer(t, false)
	for _, server := range []string{"http://taskto.example", "http://10.0.0.5", "ftp://127.0.0.1", "https://user@127.0.0.1", f.server.URL + "/path", ""} {
		conn, err := productionTunnelEndpoint().dial(t.Context(), gateRecord{credential: f.credential, server: server, account: testAccount})
		if conn != nil || !errors.Is(err, errGateRecord) {
			t.Fatalf("%q: %v %v", server, conn, err)
		}
	}
	if len(f.seen()) != 0 {
		t.Fatalf("requests: %+v", f.seen())
	}
}

func TestTheGateVerifiesTheServersCertificateAndConnectsOverTLS(t *testing.T) {
	f := newFakeServer(t, true)
	pool := x509.NewCertPool()
	pool.AddCert(f.server.Certificate())
	trusting := tunnelEndpoint{
		secure:       f.server.Client(),
		loopback:     pairLoopbackClient,
		secureDialer: &egress.Dialer{Policy: pairLoopbackPolicy},
		loopDialer:   &egress.Dialer{Policy: pairLoopbackPolicy},
		tlsConfig:    &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
	}
	g := startGate(t, always(f.record0()), tunnelIdleLimit, trusting)
	g.serveNode()
	g.start()
	if result := f.waitProbe(); result.err != nil || result.status != http.StatusOK {
		t.Fatalf("over TLS: %+v", result)
	}
	g.cancel()
	_ = g.waitEnd(t)

	untrusting := trusting
	untrusting.secure = pairHTTPSClient
	untrusting.tlsConfig = nil
	before := len(f.seen())
	if conn, err := untrusting.dial(t.Context(), f.record0()); conn != nil || err == nil {
		t.Fatalf("a certificate that is not trusted was accepted: %v %v", conn, err)
	}
	if len(f.seen()) != before {
		t.Fatalf("a request reached a server whose certificate was refused: %+v", f.seen()[before:])
	}
	f = newFakeServer(t, true)
	upgradeOnly := trusting
	upgradeOnly.tlsConfig = nil
	if conn, err := upgradeOnly.dial(t.Context(), f.record0()); conn != nil || !errors.Is(err, errTunnelCertificate) {
		t.Fatalf("the upgrade accepted a certificate that is not trusted: %v %v", conn, err)
	}
}

func TestTheUpgradeIsRefusedWithoutARedirectOrAnythingButSwitchingProtocols(t *testing.T) {
	for name, status := range map[string]int{"ok": http.StatusOK, "redirect": http.StatusFound, "not found": http.StatusNotFound} {
		t.Run(name, func(t *testing.T) {
			var followed bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/node/connect":
					w.WriteHeader(http.StatusCreated)
					_, _ = io.WriteString(w, `{"ticket":"`+strings.Repeat("a", tunnelTicketLength)+`"}`)
				case "/node/tunnel":
					if status == http.StatusFound {
						http.Redirect(w, r, "/elsewhere", status)
						return
					}
					w.WriteHeader(status)
				default:
					followed = true
				}
			}))
			defer server.Close()
			conn, err := productionTunnelEndpoint().dial(t.Context(), gateRecord{credential: testCredential(), server: server.URL, account: testAccount})
			if conn != nil || !errors.Is(err, errTunnelRefused) || followed {
				t.Fatalf("%v %v followed %v", conn, err, followed)
			}
		})
	}
}

func TestAnUpgradeThatNeverAnswersEndsAtItsDeadline(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	go func() {
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			defer func() { _ = c.Close() }()
		}
	}()
	target := &urlForTest{host: listener.Addr().String()}
	endpoint := productionTunnelEndpoint()
	endpoint.upgradeTimeout = 300 * time.Millisecond
	start := time.Now()
	type outcome struct {
		conn *tunnelConn
		err  error
	}
	done := make(chan outcome, 1)
	go func() {
		conn, err := endpoint.upgrade(t.Context(), endpoint.loopDialer, target.parse(t), testCredential(), strings.Repeat("a", tunnelTicketLength))
		done <- outcome{conn, err}
	}()
	select {
	case got := <-done:
		if got.conn != nil || got.err == nil || time.Since(start) > 5*time.Second {
			t.Fatalf("%v %v after %v", got.conn, got.err, time.Since(start))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the upgrade waited for a server that never answered")
	}
}

type urlForTest struct{ host string }

func (u *urlForTest) parse(t *testing.T) *url.URL {
	t.Helper()
	parsed, err := url.Parse("http://" + u.host)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func TestAnUpgradeResponseThatNeverEndsIsCutOffByItsSize(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	go func() {
		c, err := listener.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		chunk := []byte(strings.Repeat("a", 4096))
		_, _ = c.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nX-Pad: "))
		for {
			if _, err := c.Write(chunk); err != nil {
				return
			}
		}
	}()
	endpoint := productionTunnelEndpoint()
	endpoint.upgradeTimeout = 4 * time.Second
	target := &urlForTest{host: listener.Addr().String()}
	start := time.Now()
	conn, err := endpoint.upgrade(t.Context(), endpoint.loopDialer, target.parse(t), testCredential(), strings.Repeat("a", tunnelTicketLength))
	if conn != nil || !errors.Is(err, errTunnelRefused) || time.Since(start) > 2*time.Second {
		t.Fatalf("%v %v after %v", conn, err, time.Since(start))
	}
}

func TestCancellingAnUpgradeAfterTheTLSHandshakeClosesTheSocketWithoutARace(t *testing.T) {
	f := newFakeServer(t, true)
	f.connect = func(int) (int, string) {
		return http.StatusCreated, `{"ticket":"` + strings.Repeat("a", tunnelTicketLength) + `"}`
	}
	pool := x509.NewCertPool()
	pool.AddCert(f.server.Certificate())
	hold := make(chan struct{})
	silent := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-hold }))
	silent.TLS = &tls.Config{Certificates: f.server.TLS.Certificates, MinVersion: tls.VersionTLS12}
	silent.StartTLS()
	defer func() { close(hold); silent.Close() }()
	endpoint := tunnelEndpoint{
		loopDialer:     &egress.Dialer{Policy: pairLoopbackPolicy},
		tlsConfig:      &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
		upgradeTimeout: 5 * time.Second,
	}
	ctx, cancel := context.WithCancel(t.Context())
	target, err := url.Parse(silent.URL)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := endpoint.upgrade(ctx, endpoint.loopDialer, target, testCredential(), strings.Repeat("a", tunnelTicketLength))
		done <- err
	}()
	time.Sleep(300 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a cancelled upgrade succeeded")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancelling did not end the upgrade")
	}
}

func TestAPendingNodeConnectsOnTheSameRunOnceTheServerConfirmsIt(t *testing.T) {
	f := newFakeServer(t, false)
	var pending atomic.Bool
	pending.Store(true)
	f.connect = func(int) (int, string) {
		if pending.Load() {
			return http.StatusNotFound, ""
		}
		return http.StatusCreated, ""
	}
	g := startGate(t, always(f.record0()), tunnelIdleLimit, productionTunnelEndpoint())
	g.serveNode()
	g.start()
	deadline := time.Now().Add(5 * time.Second)
	for len(g.sleeps.durations()) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(g.sleeps.durations()) < 2 {
		t.Fatal("the gate did not back off from a pending node")
	}
	select {
	case result := <-f.probes:
		t.Fatalf("a pending node was reached: %+v", result)
	default:
	}
	if len(g.report.all()) != 0 {
		t.Fatalf("a pending node was reported as a failure: %v", g.report.all())
	}
	pending.Store(false)
	if result := f.waitProbe(); result.err != nil || result.status != http.StatusOK {
		t.Fatalf("the same gate did not answer the probe after the confirmation: %+v", result)
	}
}

func TestTheCleartextUpgradeCanOnlyReachLoopbackAndTheSecureOneOnlyWhatItsPolicyAllows(t *testing.T) {
	endpoint := productionTunnelEndpoint()
	for _, address := range []string{"8.8.8.8:80", "10.0.0.5:80", "169.254.169.254:80", "[2001:4860:4860::8888]:80"} {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		conn, err := endpoint.loopDialer.DialContext(ctx, "tcp", address)
		cancel()
		if conn != nil || !errors.Is(err, egress.ErrRefused) {
			t.Errorf("the cleartext dialer for %s: %v, %v", address, conn, err)
		}
	}
	for _, address := range []string{"10.0.0.5:443", "169.254.169.254:443", "[fd00::1]:443"} {
		conn, err := endpoint.secureDialer.DialContext(t.Context(), "tcp", address)
		if conn != nil || !errors.Is(err, egress.ErrRefused) {
			t.Errorf("the secure dialer for %s: %v, %v", address, conn, err)
		}
	}
}

func TestEachSchemeUsesItsOwnDialerForTheSecondConnection(t *testing.T) {
	closed := egress.MustParse("203.0.113.1")
	t.Run("cleartext", func(t *testing.T) {
		f := newFakeServer(t, false)
		endpoint := tunnelEndpoint{
			secure: pairLoopbackClient, loopback: pairLoopbackClient,
			secureDialer: &egress.Dialer{Policy: closed},
			loopDialer:   &egress.Dialer{Policy: pairLoopbackPolicy},
		}
		conn, err := endpoint.dial(t.Context(), f.record0())
		if err != nil {
			t.Fatalf("the cleartext upgrade did not use the loopback dialer: %v", err)
		}
		_ = conn.Close()
	})
	t.Run("secure", func(t *testing.T) {
		f := newFakeServer(t, true)
		pool := x509.NewCertPool()
		pool.AddCert(f.server.Certificate())
		endpoint := tunnelEndpoint{
			secure: f.server.Client(), loopback: pairLoopbackClient,
			secureDialer: &egress.Dialer{Policy: pairLoopbackPolicy},
			loopDialer:   &egress.Dialer{Policy: closed},
			tlsConfig:    &tls.Config{RootCAs: pool},
		}
		conn, err := endpoint.dial(t.Context(), f.record0())
		if err != nil {
			t.Fatalf("the secure upgrade did not use the secure dialer: %v", err)
		}
		_ = conn.Close()
	})
}

func TestTheServerReachesTheSameNodeThroughASecondTunnelAfterTheFirstEnds(t *testing.T) {
	f := newFakeServer(t, false)
	f.dropFirst = 1
	g := startGate(t, always(f.record0()), tunnelIdleLimit, productionTunnelEndpoint())
	nodeEnded := g.serveNode()
	g.start()
	for i := 1; i <= 2; i++ {
		if result := f.waitProbe(); result.err != nil || result.status != http.StatusOK {
			t.Fatalf("probe %d through its tunnel: %+v", i, result)
		}
	}
	f.waitTunnels(t, 2)
	select {
	case err := <-g.ended:
		t.Fatalf("the gate ended with the first tunnel: %v", err)
	case err := <-nodeEnded:
		t.Fatalf("the node ended with the first tunnel: %v", err)
	default:
	}
	g.cancel()
	_ = g.waitEnd(t)
}
