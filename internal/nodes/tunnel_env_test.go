package nodes

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

const goodHealth = `{"protocol":1,"version":"1","os":"linux","arch":"amd64","boot":"b1","clis":{},"allow_unprompted":false}`

var clockBase = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

type pauser struct {
	hit     chan struct{}
	release chan struct{}
	once    sync.Once
}

type envOptions struct {
	tweak    func(*Service)
	wrap     func(http.Handler) http.Handler
	unpaired bool
}

type tunnelEnv struct {
	*fixture
	srv     *httptest.Server
	node    PairedNode
	live    *liveNode
	pauses  sync.Map
	elapsed atomic.Int64
}

func newTunnelEnv(t *testing.T, opts ...envOptions) *tunnelEnv {
	t.Helper()
	f := newFixture(t)
	e := &tunnelEnv{fixture: f}
	paired := true
	for _, o := range opts {
		paired = paired && !o.unpaired
	}
	if paired {
		e.node = f.granted(1, 3)
	}
	f.s.now = func() time.Time { return clockBase.Add(time.Duration(e.elapsed.Load())) }
	f.s.poll = 20 * time.Millisecond
	f.s.health = 400 * time.Millisecond
	f.s.step = func(name string) {
		if v, ok := e.pauses.Load(name); ok {
			p := v.(*pauser)
			p.hit <- struct{}{}
			<-p.release
		}
	}
	h := f.h
	for _, o := range opts {
		if o.tweak != nil {
			o.tweak(f.s)
		}
		if o.wrap != nil {
			h = o.wrap(h)
		}
	}
	e.srv = httptest.NewServer(h)
	t.Cleanup(e.srv.Close)
	t.Cleanup(func() { _ = f.s.Close() })
	return e
}

func (e *tunnelEnv) advance(d time.Duration) { e.elapsed.Add(int64(d)) }

func (e *tunnelEnv) pauseAt(name string) *pauser {
	p := &pauser{hit: make(chan struct{}, 8), release: make(chan struct{})}
	e.pauses.Store(name, p)
	e.t.Cleanup(p.open)
	return p
}

func (e *tunnelEnv) resume(name string, p *pauser) {
	e.pauses.Delete(name)
	p.open()
}

func (p *pauser) open() { p.once.Do(func() { close(p.release) }) }

func (p *pauser) wait(t *testing.T) {
	t.Helper()
	select {
	case <-p.hit:
	case <-time.After(5 * time.Second):
		t.Fatal("the request never reached the pause")
	}
}

type reply struct {
	status int
	body   string
}

func (e *tunnelEnv) post(credential, body string, headers ...string) reply {
	e.t.Helper()
	req, err := http.NewRequest(http.MethodPost, e.srv.URL+"/node/connect", strings.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if credential != "" {
		req.Header.Set("Authorization", "Bearer "+credential)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return reply{resp.StatusCode, string(data)}
}

const connectBody = `{"protocol":1,"version":"1"}`

func (e *tunnelEnv) ticket(credential string) string {
	e.t.Helper()
	r := e.post(credential, connectBody)
	if r.status != http.StatusCreated {
		e.t.Fatalf("connect: %d %s", r.status, r.body)
	}
	if strings.Contains(r.body, credential) {
		e.t.Fatal("the reply carries the credential")
	}
	const prefix = `{"ticket":"`
	if !strings.HasPrefix(r.body, prefix) {
		e.t.Fatalf("reply: %s", r.body)
	}
	return strings.TrimPrefix(r.body, prefix)[:22]
}

func (e *tunnelEnv) dial(credential, ticket string, headers ...string) (*websocket.Conn, error) {
	cfg, err := websocket.NewConfig("ws"+strings.TrimPrefix(e.srv.URL, "http")+"/node/tunnel", "http://localhost")
	if err != nil {
		e.t.Fatal(err)
	}
	cfg.Origin = &url.URL{}
	cfg.Header = http.Header{}
	if credential != "" {
		cfg.Header.Set("Authorization", "Bearer "+credential)
	}
	if ticket != "" {
		cfg.Header.Set("X-Taskto-Tunnel-Ticket", ticket)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		cfg.Header.Set(headers[i], headers[i+1])
	}
	return websocket.DialConfig(cfg)
}

type liveNode struct {
	conn *tunnelConn
	ws   *websocket.Conn
}

func (n *liveNode) closed() bool {
	select {
	case <-n.conn.Done():
		return true
	default:
		return false
	}
}

func (e *tunnelEnv) serveNode(ws *websocket.Conn, h http.Handler) *liveNode {
	ctx, cancel := context.WithCancel(context.Background())
	n := &liveNode{conn: newTunnelConn(ws), ws: ws}
	listener := &tunnelTestListener{conn: n.conn, done: ctx.Done(), cancel: cancel}
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	srv := &http.Server{Protocols: protocols, Handler: h, ReadHeaderTimeout: time.Minute}
	go func() { _ = srv.Serve(listener) }()
	e.t.Cleanup(func() { _ = srv.Close(); _ = ws.Close(); cancel() })
	return n
}

func (e *tunnelEnv) up(credential string, h http.Handler) *liveNode {
	e.t.Helper()
	ws, err := e.dial(credential, e.ticket(credential))
	if err != nil {
		e.t.Fatal(err)
	}
	return e.serveNode(ws, h)
}

func (e *tunnelEnv) upHealthy(user, node int64, credential string, h http.Handler) *liveNode {
	e.t.Helper()
	n := e.up(credential, h)
	eventually(e.t, "the tunnel to answer", func() bool { return e.s.Client(user, node) != nil })
	return n
}

func healthy() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/health" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, goodHealth)
	})
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func eventuallyWithin(t *testing.T, limit time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (e *tunnelEnv) gone(node int64) bool { return e.s.reg.Current(node) == nil }

func (e *tunnelEnv) snapshot() string {
	e.t.Helper()
	rows, err := e.s.db.Query(`SELECT id,user_id,confirmed_at,removed_at,last_seen_at,last_address FROM nodes ORDER BY id`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out strings.Builder
	for rows.Next() {
		vals := make([]any, 6)
		ptrs := make([]any, 6)
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			e.t.Fatal(err)
		}
		fmt.Fprintln(&out, vals...)
	}
	e.s.reg.mu.Lock()
	defer e.s.reg.mu.Unlock()
	for node := int64(1); node <= 4; node++ {
		if entry := e.s.reg.entries[node]; entry != nil {
			fmt.Fprintln(&out, node, entry.user, entry.ticket, entry.deadline, entry.closing)
		}
	}
	return out.String()
}

func (e *tunnelEnv) claimed(node int64) bool {
	e.s.reg.mu.Lock()
	defer e.s.reg.mu.Unlock()
	entry := e.s.reg.entries[node]
	return entry != nil && entry.claimed
}

func (e *tunnelEnv) holdsAClaim() bool {
	e.s.reg.mu.Lock()
	defer e.s.reg.mu.Unlock()
	for _, entry := range e.s.reg.entries {
		if entry.claimed {
			return true
		}
	}
	return len(e.s.upgrades) > 0
}

func (e *tunnelEnv) lastAddress(node int64) (address *string) {
	e.t.Helper()
	if err := e.s.db.QueryRow(`SELECT last_address FROM nodes WHERE id=?`, node).Scan(&address); err != nil {
		e.t.Fatal(err)
	}
	return address
}

func (e *tunnelEnv) lastSeen(node int64) (seen *int64) {
	e.t.Helper()
	if err := e.s.db.QueryRow(`SELECT last_seen_at FROM nodes WHERE id=?`, node).Scan(&seen); err != nil {
		e.t.Fatal(err)
	}
	return seen
}

func (e *tunnelEnv) secondNode() PairedNode {
	e.t.Helper()
	n := e.pair(2, "192.0.2.3:1")
	body := fmt.Sprintf(`{"password":%q,"workspaces":[2]}`, testPassword)
	if w := e.request("POST", fmt.Sprintf("/api/me/nodes/%d/confirm", n.NodeID), body, 2, "192.0.2.3:1"); w.Code != 204 {
		e.t.Fatalf("confirm: %d %s", w.Code, w.Body)
	}
	return n
}
