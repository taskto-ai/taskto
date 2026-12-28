package nodes

import (
	"context"
	"io"
	"net"
	"net/http"
	"runtime"
	"strings"
	"testing"
	"time"
)

type cannedHealth struct {
	body    []byte
	headers http.Header
}

func (c cannedHealth) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Header: c.headers, Body: io.NopCloser(strings.NewReader(string(c.body)))}, nil
}

func TestOnlyTheExactHeaderMakesANodeReportTheHomeConnection(t *testing.T) {
	body := healthBody(t, nil)
	for name, tc := range map[string]struct {
		headers http.Header
		want    bool
	}{
		"an older node sends none": {http.Header{}, false},
		"one":                      {http.Header{HomeConnectionHeader: {"1"}}, true},
		"zero":                     {http.Header{HomeConnectionHeader: {"0"}}, false},
		"true":                     {http.Header{HomeConnectionHeader: {"true"}}, false},
		"padded":                   {http.Header{HomeConnectionHeader: {"01"}}, false},
		"two values":               {http.Header{HomeConnectionHeader: {"1", "1"}}, false},
		"one list":                 {http.Header{HomeConnectionHeader: {"1, 1"}}, false},
		"empty":                    {http.Header{HomeConnectionHeader: {""}}, false},
	} {
		got, err := fetchNodeHealth(t.Context(), cannedHealth{body: body, headers: tc.headers}, time.Second)
		if err != nil || got.home != tc.want || got.restricted {
			t.Errorf("%s: %v %v", name, got, err)
		}
	}
	if _, err := fetchNodeHealth(t.Context(), cannedHealth{body: []byte(`{}`), headers: http.Header{HomeConnectionHeader: {"1"}}}, time.Second); err == nil {
		t.Error("a bad body was accepted because of the header")
	}
	if err := fetchHealth(t.Context(), cannedHealth{body: body, headers: http.Header{HomeConnectionHeader: {"1"}}}, time.Second); err != nil {
		t.Errorf("the plain check: %v", err)
	}
}

func TestTheCapabilityBelongsToTheTunnelThatReportedItAndNotToTheNode(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	if e.s.reg.HomeConnection(1, node) {
		t.Fatal("a node with no tunnel reports it")
	}
	e.tunnel(1, node)
	if !e.s.reg.HomeConnection(1, node) {
		t.Fatal("the tunnel's report was lost")
	}
	if e.s.reg.HomeConnection(2, node) {
		t.Error("another person is told the node has it")
	}
	e.noHome.Store(true)
	replacement := e.tunnel(1, node)
	if e.s.reg.HomeConnection(1, node) || replacement.HomeConnection() {
		t.Fatal("a tunnel that doesn't report it inherited the old one's")
	}
	e.noHome.Store(false)
	e.tunnel(1, node)
	if !e.s.reg.HomeConnection(1, node) {
		t.Fatal("a reconnect that reports it didn't set it")
	}
	if err := e.s.reg.CloseNode(node); err != nil {
		t.Fatal(err)
	}
	if e.s.reg.HomeConnection(1, node) {
		t.Error("a closed tunnel still reports it")
	}
}

func TestTheRouteChoiceCarriesTheCapabilityOfTheLiveTunnelOnly(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	if err := chooseRoute(t, e.s, 1, node); err != nil {
		t.Fatal(err)
	}
	c, err := e.s.BrowserRoute(context.Background(), 1)
	if err != nil || !c.Chosen || c.Online || c.HomeConnection {
		t.Fatalf("offline: %+v %v", c, err)
	}
	e.noHome.Store(true)
	e.tunnel(1, node)
	if c, _ = e.s.BrowserRoute(context.Background(), 1); !c.Online || c.HomeConnection {
		t.Fatalf("a tunnel that doesn't report it: %+v", c)
	}
	e.noHome.Store(false)
	e.tunnel(1, node)
	if c, _ = e.s.BrowserRoute(context.Background(), 1); !c.Online || !c.HomeConnection {
		t.Fatalf("a tunnel that reports it: %+v", c)
	}
	mustExec(t, e.d, `UPDATE nodes SET removed_at=1 WHERE id=?`, node)
	if c, _ = e.s.BrowserRoute(context.Background(), 1); c.Live || c.HomeConnection {
		t.Fatalf("a removed node: %+v", c)
	}
}

func TestAStreamToATunnelThatDoesNotReportTheHomeConnectionIsRefusedAndTheNodeIsNeverAsked(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.noHome.Store(true)
	e.tunnel(1, node)
	g := e.grant(1, node)
	if _, status := e.openOrigin(g.Secret); status != int(homeStatusFailed) {
		t.Fatalf("status %d", status)
	}
	if e.asked.Load() != 0 {
		t.Fatal("the node was asked")
	}
	e.noHome.Store(false)
	e.tunnel(1, node)
	c, status := e.openOrigin(g.Secret)
	if status != int(homeStatusOK) {
		t.Fatalf("after a capable reconnect: status %d", status)
	}
	_ = c
	e.origin.next(t)
}

func TestLosingAndRegainingTheCapabilityKeepsTheGrantAndNeverReplaysAStream(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	g := e.grant(1, node)
	first, status := e.openOrigin(g.Secret)
	if status != int(homeStatusOK) {
		t.Fatalf("on the capable tunnel: %d", status)
	}
	e.origin.next(t)
	if err := e.s.reg.CloseNode(node); err != nil {
		t.Fatal(err)
	}
	if !ended(t, first) {
		t.Fatal("the stream outlived its tunnel")
	}
	if _, status := e.openOrigin(g.Secret); status != int(homeStatusOffline) {
		t.Fatalf("with no tunnel: %d", status)
	}
	e.noHome.Store(true)
	e.tunnel(1, node)
	if _, status := e.openOrigin(g.Secret); status != int(homeStatusFailed) {
		t.Fatalf("on a tunnel that doesn't report it: %d", status)
	}
	if e.asked.Load() != 1 {
		t.Fatalf("the node was asked %d times", e.asked.Load())
	}
	e.noHome.Store(false)
	e.tunnel(1, node)
	second, status := e.openOrigin(g.Secret)
	if status != int(homeStatusOK) {
		t.Fatalf("on the capable tunnel again, with the grant it had: %d", status)
	}
	e.origin.next(t)
	_ = second
	if e.asked.Load() != 2 {
		t.Fatalf("the node was asked %d times, want one new stream", e.asked.Load())
	}
	again, err := e.s.HomeGrant(t.Context(), 1, node, homeTestUID)
	if err != nil || again.Secret != nil || again.Fingerprint != g.Fingerprint {
		t.Fatalf("the grant was replaced: %+v %v", again, err)
	}
}

func TestOnlineAndCapableAreReadFromOneReservation(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	online, home := e.s.reg.HomeRoute(1, node)
	if !online || !home {
		t.Fatalf("%v %v", online, home)
	}
	if online, home = e.s.reg.HomeRoute(2, node); online || home {
		t.Fatalf("another person: %v %v", online, home)
	}
	if err := e.s.reg.CloseNode(node); err != nil {
		t.Fatal(err)
	}
	if online, home = e.s.reg.HomeRoute(1, node); online || home {
		t.Fatalf("a closed tunnel: %v %v", online, home)
	}
}

func TestACheckForRoutingNeedsAServingBridgeAndACapableOnlineComputer(t *testing.T) {
	s, _ := setup(t)
	node := confirmed(t, s, 1, 1).ID
	if err := s.CanRoute(1, node); err == nil {
		t.Fatal("routing was allowed with no bridge")
	}
	e := newHomeEnv(t)
	n := e.node(1, 1)
	if !e.s.HomeReady() {
		t.Fatal("a service that serves its socket isn't ready")
	}
	if err := e.s.CanRoute(1, n); err != nil {
		t.Fatalf("an offline computer can be chosen: %v", err)
	}
	e.noHome.Store(true)
	e.tunnel(1, n)
	if err := e.s.CanRoute(1, n); err == nil {
		t.Fatal("an online computer that doesn't report it was accepted")
	}
	e.noHome.Store(false)
	e.tunnel(1, n)
	if err := e.s.CanRoute(1, n); err != nil {
		t.Fatalf("a capable one: %v", err)
	}
	if err := e.s.CanRoute(2, n); err != nil {
		t.Fatalf("another person's node is the choice check's to refuse: %v", err)
	}
	e.s.home.mu.Lock()
	e.s.home.closed = true
	e.s.home.mu.Unlock()
	if e.s.HomeReady() {
		t.Fatal("a closing service is ready")
	}
}

func healthyWithHomeConnection() http.Handler {
	next := healthy()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(HomeConnectionHeader, "1")
		next.ServeHTTP(w, r)
	})
}

func TestATunnelsHealthReplyDecidesWhatItsReservationReports(t *testing.T) {
	for name, tc := range map[string]struct {
		handler http.Handler
		want    bool
	}{
		"a node that sends the header": {healthyWithHomeConnection(), true},
		"a node that sends no header":  {healthy(), false},
		"a node whose header is not 1": {http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set(HomeConnectionHeader, "true")
			healthy().ServeHTTP(w, r)
		}), false},
		"a node with the header repeated": {http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Add(HomeConnectionHeader, "1")
			w.Header().Add(HomeConnectionHeader, "1")
			healthy().ServeHTTP(w, r)
		}), false},
	} {
		t.Run(name, func(t *testing.T) {
			e := newTunnelEnv(t)
			node := e.node.NodeID
			e.upHealthy(1, node, e.node.Credential, tc.handler)
			online, home := e.s.reg.HomeRoute(1, node)
			if !online || home != tc.want {
				t.Fatalf("online %v, reports the home connection %v, want %v", online, home, tc.want)
			}
		})
	}
}

func TestOnlineAndCapableNeverComeFromTwoDifferentMomentsOfTheReservation(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	e.s.reg.mu.Lock()
	entry := e.s.reg.entries[node]
	e.s.reg.mu.Unlock()
	stop := make(chan struct{})
	flipped := make(chan struct{})
	go func() {
		defer close(flipped)
		for {
			select {
			case <-stop:
				return
			default:
			}
			e.s.reg.mu.Lock()
			entry.closing = !entry.closing
			e.s.reg.mu.Unlock()
			runtime.Gosched()
		}
	}()
	defer func() {
		close(stop)
		<-flipped
		e.s.reg.mu.Lock()
		entry.closing = false
		e.s.reg.mu.Unlock()
	}()
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		if online, home := e.s.reg.HomeRoute(1, node); online != home {
			t.Fatalf("online %v and capable %v were read at different moments", online, home)
		}
	}
}

func (m *homeRoute) pendingCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.pending)
}

func TestAHomeConnectionLeavesThePendingSetWhenItsPrefaceEndsAndTheServiceKeepsRunning(t *testing.T) {
	e := newHomeEnv(t)
	for _, finish := range []struct {
		name string
		do   func(c net.Conn)
	}{
		{"the client closes before it finishes", func(c net.Conn) { _ = c.Close() }},
		{"the preface is refused", func(c net.Conn) {
			_, _ = c.Write(homePreface(make([]byte, 32), 443, "example.test"))
			_, _ = io.ReadFull(c, make([]byte, 1))
		}},
	} {
		c := e.dial()
		if _, err := c.Write([]byte("TT")); err != nil {
			t.Fatal(err)
		}
		eventually(t, finish.name+": the connection to be waited on", func() bool { return e.s.home.pendingCount() == 1 })
		finish.do(c)
		eventually(t, finish.name+": the connection to leave the pending set", func() bool { return e.s.home.pendingCount() == 0 })
	}
}

func TestAComputerThatSaysItIsRestrictedInAnyWayAsksAlways(t *testing.T) {
	body := healthBody(t, nil)
	for value, want := range map[string]bool{"": false, "1": true, "0": true, "yes": true} {
		headers := http.Header{}
		if value != "" {
			headers.Set(RestrictedHeader, value)
		}
		if got, err := fetchNodeHealth(t.Context(), cannedHealth{body: body, headers: headers}, time.Second); err != nil || got.restricted != want || got.home {
			t.Errorf("%q: %+v %v", value, got, err)
		}
	}
	reg := NewRegistry()
	if !reg.AsksAlways(1) {
		t.Error("a computer with no tunnel may allow everything")
	}
	entry := &Reservation{registry: reg, node: 1, traits: nodeTraits{}}
	reg.entries[1] = entry
	if !reg.AsksAlways(1) {
		t.Error("a computer that has not said yet may allow everything")
	}
	entry.client = &http.ClientConn{}
	if reg.AsksAlways(1) {
		t.Error("an ordinary computer always asks")
	}
	entry.traits.restricted = true
	if !reg.AsksAlways(1) {
		t.Error("a restricted computer may allow everything")
	}
}
