package nodes

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/drain"
	"taskto.ai/taskto/internal/egress"
)

const homeTestUID = 4242

type homeEnv struct {
	t       *testing.T
	s       *Service
	d       *sql.DB
	origin  *homeOrigin
	clock   *fakeHomeClock
	tracker *drain.Tracker
	ln      net.Listener
	uid     atomic.Uint32
	asked   atomic.Int64
	steps   sync.Map
	served  chan error
	noHome  atomic.Bool
}

type homeStep struct {
	hit     chan struct{}
	release chan struct{}
	once    sync.Once
}

func (p *homeStep) open() { p.once.Do(func() { close(p.release) }) }

type homeOption func(*homeRoute)

func withPreface(d time.Duration) homeOption { return func(m *homeRoute) { m.preface = d } }

func withRowWait(d time.Duration) homeOption { return func(m *homeRoute) { m.rowWait = d } }

func withOpenWait(d time.Duration) homeOption { return func(m *homeRoute) { m.openWait = d } }

func newHomeEnv(t *testing.T, opts ...homeOption) *homeEnv {
	t.Helper()
	s, d := setup(t)
	extraWorkspaces(t, d)
	e := &homeEnv{t: t, s: s, d: d, origin: startHomeOrigin(t), clock: newFakeHomeClock(), tracker: drain.New(), served: make(chan error, 1)}
	e.uid.Store(homeTestUID)
	s.home.clock = e.clock.clock()
	s.home.peerUID = func(net.Conn) (uint32, error) { return e.uid.Load(), nil }
	s.home.recheck = time.Hour
	s.home.rowWait = 2 * time.Second
	s.home.preface = 2 * time.Second
	for _, o := range opts {
		o(s.home)
	}
	s.step = func(name string) {
		if v, ok := e.steps.Load(name); ok {
			p := v.(*homeStep)
			p.hit <- struct{}{}
			<-p.release
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	e.ln = ln
	go func() { e.served <- s.ServeHome(ln, e.tracker) }()
	t.Cleanup(func() {
		e.tracker.Stop()
		_ = s.Close()
	})
	waitHomeServing(s)
	return e
}

func waitHomeServing(s *Service) {
	deadline := time.Now().Add(5 * time.Second)
	for !s.HomeReady() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
}

func (e *homeEnv) pause(name string) *homeStep {
	p := &homeStep{hit: make(chan struct{}, 64), release: make(chan struct{})}
	e.steps.Store(name, p)
	e.t.Cleanup(p.open)
	return p
}

func (e *homeEnv) wait(p *homeStep) {
	e.t.Helper()
	select {
	case <-p.hit:
	case <-time.After(5 * time.Second):
		e.t.Fatal("the step was never reached")
	}
}

func (e *homeEnv) resume(name string, p *homeStep) {
	e.steps.Delete(name)
	p.open()
}

func (e *homeEnv) node(user int64, workspace int64) int64 {
	e.t.Helper()
	return confirmed(e.t, e.s, user, workspace).ID
}

type countingHandler struct {
	next  http.Handler
	asked *atomic.Int64
}

func (h countingHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.asked.Add(1)
	h.next.ServeHTTP(w, r)
}

func (e *homeEnv) epochs(node, user int64) lossEpochs {
	e.t.Helper()
	var epochs lossEpochs
	if err := e.d.QueryRow(`SELECT loss_epoch, (SELECT u.node_loss_epoch FROM users u WHERE u.id=nodes.user_id) FROM nodes WHERE id=? AND user_id=?`, node, user).Scan(&epochs.node, &epochs.user); err != nil {
		e.t.Fatal(err)
	}
	return epochs
}

func (e *homeEnv) identity(user int64) string {
	e.t.Helper()
	var identity string
	if err := e.d.QueryRow(`SELECT cli_identity FROM users WHERE id=?`, user).Scan(&identity); err != nil {
		e.t.Fatal(err)
	}
	return identity
}

func (e *homeEnv) tunnel(user, node int64) *Reservation {
	return e.tunnelWith(user, node, nil, nil)
}

func (e *homeEnv) tunnelWith(user, node int64, wrap func(http.Handler) http.Handler, closer func(net.Conn) io.Closer) *Reservation {
	e.t.Helper()
	h, err := newHomeConnection(e.identity(user), homeConnectionSettings{AllowPorts: []int{e.origin.port()}})
	if err != nil {
		e.t.Fatal(err)
	}
	h.dialer = &egress.Dialer{Policy: egress.MustParse("public,127.0.0.1")}
	var handler http.Handler = countingHandler{next: h, asked: &e.asked}
	if wrap != nil {
		handler = wrap(handler)
	}
	gate, nodeSide := tcpPair(e.t)
	go func() { _ = serveNodeLink(nodeSide, handler) }()
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	transport := &http.Transport{Protocols: protocols, DialContext: func(context.Context, string, string) (net.Conn, error) { return gate, nil }}
	ctx, cancel := context.WithTimeout(e.t.Context(), 5*time.Second)
	defer cancel()
	client, err := transport.NewClientConn(ctx, "http", "node:80")
	if err != nil {
		e.t.Fatal(err)
	}
	current := e.s.reg.Current(node)
	res, _, err := e.s.reg.reserveAt(node, user, e.identity(user), e.epochs(node, user), current)
	if err != nil {
		e.t.Fatal(err)
	}
	var conn io.Closer = gate
	if closer != nil {
		conn = closer(gate)
	}
	if !res.Join(conn) || !res.setClient(client, nodeTraits{home: !e.noHome.Load()}) {
		e.t.Fatal("the reservation refused the tunnel")
	}
	return res
}

func (e *homeEnv) grant(user, node int64) HomeGrant {
	e.t.Helper()
	g, err := e.s.HomeGrant(e.t.Context(), user, node, homeTestUID)
	if err != nil {
		e.t.Fatal(err)
	}
	if g.Secret == nil {
		e.t.Fatal("no secret from a new grant")
	}
	return g
}

func homePreface(secret []byte, port int, host string) []byte {
	out := []byte("TTHR")
	out = append(out, 1)
	out = append(out, secret...)
	out = append(out, byte(port>>8&0xff), byte(port&0xff), byte(len(host)&0xff))
	return append(out, host...)
}

func (e *homeEnv) dial() net.Conn {
	e.t.Helper()
	c, err := net.Dial("tcp", e.ln.Addr().String())
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { _ = c.Close() })
	return c
}

func (e *homeEnv) open(secret []byte, port int, host string) (net.Conn, int) {
	e.t.Helper()
	c := e.dial()
	if _, err := c.Write(homePreface(secret, port, host)); err != nil {
		e.t.Fatal(err)
	}
	return c, readStatus(e.t, c)
}

func (e *homeEnv) openOrigin(secret []byte) (net.Conn, int) {
	return e.open(secret, e.origin.port(), "127.0.0.1")
}

func readStatus(t *testing.T, c net.Conn) int {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	var b [1]byte
	if _, err := io.ReadFull(c, b[:]); err != nil {
		return -1
	}
	_ = c.SetReadDeadline(time.Time{})
	return int(b[0])
}

func (e *homeEnv) stream(secret []byte) (net.Conn, net.Conn) {
	e.t.Helper()
	c, status := e.openOrigin(secret)
	if status != 0 {
		e.t.Fatalf("status %d", status)
	}
	return c, e.origin.next(e.t)
}

func ended(t *testing.T, c net.Conn) bool {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		_, err := c.Read(make([]byte, 64))
		if err != nil {
			return !isTimeout(err)
		}
	}
}

func (c *fakeHomeClock) live() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, t := range c.timers {
		if t.live {
			n++
		}
	}
	return n
}

func refusedAtOnce(c net.Conn) bool {
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, err := c.Read(make([]byte, 1))
	return n == 0 && err != nil && !isTimeout(err)
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func (e *homeEnv) idle() bool {
	e.s.home.mu.Lock()
	defer e.s.home.mu.Unlock()
	return len(e.s.home.grants) == 0 && len(e.s.home.retiring) == 0 && len(e.s.home.open) == 0 && len(e.s.home.byUser) == 0
}

func (e *homeEnv) loseLastWorkspace(node int64) {
	e.t.Helper()
	mustExec(e.t, e.d, `DELETE FROM node_workspaces WHERE node_id=?`, node)
	mustExec(e.t, e.d, `UPDATE nodes SET loss_epoch=loss_epoch+1 WHERE id=?`, node)
}

func (e *homeEnv) restoreWorkspace(node, user int64) {
	e.t.Helper()
	mustExec(e.t, e.d, `INSERT INTO node_workspaces(node_id,workspace_id,user_id) VALUES(?,?,?)`, node, 1, user)
}
