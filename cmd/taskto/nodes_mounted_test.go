package main

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/drain"
	"taskto.ai/taskto/internal/lockfile"
	"taskto.ai/taskto/internal/nodes"
)

const mountedPassword = "fake-owner-password"

type mountedClient struct {
	t    *testing.T
	base string
	http *http.Client
}

func newMountedClient(t *testing.T, addr string) *mountedClient {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &mountedClient{t: t, base: "http://" + addr, http: &http.Client{Jar: jar}}
}

func (c *mountedClient) do(method, path string, body any, headers ...string) (int, []byte) {
	c.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			c.t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, c.base+path, reader)
	if err != nil {
		c.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	res, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	out, err := io.ReadAll(res.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	return res.StatusCode, out
}

func (c *mountedClient) expect(status int, method, path string, body any, headers ...string) []byte {
	c.t.Helper()
	got, out := c.do(method, path, body, headers...)
	if got != status {
		c.t.Fatalf("%s %s = %d %s, want %d", method, path, got, out, status)
	}
	return out
}

func mountedConfig(t *testing.T, dir string, on bool) config.Config {
	t.Helper()
	cfg := config.Default()
	cfg.Addr = "127.0.0.1:0"
	cfg.DataDir = dir
	cfg.InsecureCookies = true
	cfg.PairedComputers = on
	return cfg
}

type signedUp struct {
	user, workspace int64
}

func runMounted(t *testing.T, cfg config.Config) (string, func() error) {
	t.Helper()
	addr, stop := startRun(t, cfg)
	var once sync.Once
	var result error
	stopOnce := func() error {
		once.Do(func() { result = stop() })
		return result
	}
	t.Cleanup(func() { _ = stopOnce() })
	return addr, stopOnce
}

func signUp(t *testing.T, c *mountedClient, token string) signedUp {
	t.Helper()
	var me struct {
		User       struct{ ID int64 } `json:"user"`
		Workspaces []struct{ ID int64 }
	}
	raw := c.expect(http.StatusCreated, http.MethodPost, "/api/setup", map[string]string{
		"email": "owner@example.com", "name": "Owner", "password": mountedPassword, "workspace_name": "Home", "setup_token": token,
	})
	if err := json.Unmarshal(raw, &me); err != nil {
		t.Fatal(err)
	}
	return signedUp{user: me.User.ID, workspace: me.Workspaces[0].ID}
}

type pairedOnServer struct {
	node       int64
	credential string
}

func pairOnServer(t *testing.T, c *mountedClient, workspace int64) pairedOnServer {
	t.Helper()
	var code struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(c.expect(http.StatusCreated, http.MethodPost, "/api/me/nodes/pairing", map[string]string{"password": mountedPassword}), &code); err != nil {
		t.Fatal(err)
	}
	var paired struct {
		NodeID     int64  `json:"node_id"`
		Credential string `json:"credential"`
	}
	raw := c.expect(http.StatusCreated, http.MethodPost, "/node/pair", map[string]any{"code": code.Code, "name": "laptop", "os": "linux", "version": "1", "protocol": 1, "arch": "amd64"})
	if err := json.Unmarshal(raw, &paired); err != nil {
		t.Fatal(err)
	}
	c.expect(http.StatusNoContent, http.MethodPost, fmt.Sprintf("/api/me/nodes/%d/confirm", paired.NodeID), map[string]any{"password": mountedPassword, "workspaces": []int64{workspace}})
	return pairedOnServer{node: paired.NodeID, credential: paired.Credential}
}

func (p pairedOnServer) bearer() string { return "Bearer " + p.credential }

func connectTicket(t *testing.T, c *mountedClient, p pairedOnServer) string {
	t.Helper()
	var ticket struct {
		Ticket string `json:"ticket"`
	}
	raw := c.expect(http.StatusCreated, http.MethodPost, "/node/connect", map[string]any{"protocol": 1, "version": "1"}, "Authorization", p.bearer())
	if err := json.Unmarshal(raw, &ticket); err != nil {
		t.Fatal(err)
	}
	return ticket.Ticket
}

type binaryConn struct {
	ws      *websocket.Conn
	pending []byte
}

func (b *binaryConn) Read(p []byte) (int, error) {
	for len(b.pending) == 0 {
		if err := websocket.Message.Receive(b.ws, &b.pending); err != nil {
			return 0, err
		}
	}
	n := copy(p, b.pending)
	b.pending = b.pending[n:]
	return n, nil
}

func (b *binaryConn) Write(p []byte) (int, error) {
	if err := websocket.Message.Send(b.ws, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (b *binaryConn) Close() error                       { return b.ws.Close() }
func (b *binaryConn) LocalAddr() net.Addr                { return b.ws.LocalAddr() }
func (b *binaryConn) RemoteAddr() net.Addr               { return b.ws.RemoteAddr() }
func (b *binaryConn) SetDeadline(t time.Time) error      { return b.ws.SetDeadline(t) }
func (b *binaryConn) SetReadDeadline(t time.Time) error  { return b.ws.SetReadDeadline(t) }
func (b *binaryConn) SetWriteDeadline(t time.Time) error { return b.ws.SetWriteDeadline(t) }

type oneConn struct {
	conn net.Conn
	once sync.Once
	done chan struct{}
}

func (l *oneConn) Accept() (net.Conn, error) {
	var c net.Conn
	l.once.Do(func() { c = l.conn })
	if c != nil {
		return c, nil
	}
	<-l.done
	return nil, net.ErrClosed
}
func (l *oneConn) Close() error   { return nil }
func (l *oneConn) Addr() net.Addr { return l.conn.LocalAddr() }

type liveTunnel struct {
	conn    *binaryConn
	probed  chan string
	stopped chan struct{}
}

func joinTunnel(t *testing.T, addr string, p pairedOnServer, ticket string) *liveTunnel {
	t.Helper()
	header := http.Header{}
	header.Set("Authorization", p.bearer())
	header.Set("X-Taskto-Tunnel-Ticket", ticket)
	ws, err := websocket.DialConfig(&websocket.Config{
		Location: &url.URL{Scheme: "ws", Host: addr, Path: "/node/tunnel"},
		Origin:   &url.URL{},
		Version:  websocket.ProtocolVersionHybi13,
		Header:   header,
	})
	if err != nil {
		t.Fatal(err)
	}
	conn := &binaryConn{ws: ws}
	live := &liveTunnel{conn: conn, probed: make(chan string, 4), stopped: make(chan struct{})}
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	srv := &http.Server{Protocols: protocols, ReadHeaderTimeout: time.Minute, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case live.probed <- r.Method + " " + r.URL.Path + " " + r.Header.Get("X-Taskto-Identity"):
		default:
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"protocol":1,"version":"1","os":"linux","arch":"amd64","boot":"b1","clis":{},"allow_unprompted":false}`)
	})}
	go func() {
		_ = srv.Serve(&oneConn{conn: conn, done: live.stopped})
	}()
	t.Cleanup(func() {
		close(live.stopped)
		_ = srv.Close()
		_ = ws.Close()
	})
	return live
}

func (l *liveTunnel) closes(within time.Duration) bool {
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(io.Discard, l.conn.ws)
	}()
	select {
	case <-done:
		return true
	case <-time.After(within):
		return false
	}
}

func openDataDB(t *testing.T, dir string) *sql.DB {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(dir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func scalarOf(t *testing.T, d *sql.DB, query string, args ...any) int64 {
	t.Helper()
	var n sql.NullInt64
	if err := d.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n.Int64
}

func TestTheRealServerServesTheComputersRoutesAndTheTunnelWhenTheOperatorTurnsThemOn(t *testing.T) {
	logs := captureLog(t)
	dir := t.TempDir()
	addr, stop := runMounted(t, mountedConfig(t, dir, true))
	c := newMountedClient(t, addr)
	token := setupTokenLine.FindStringSubmatch(logs.String())
	if token == nil {
		t.Fatal("no setup token")
	}
	me := signUp(t, c, token[1])
	var meReply struct {
		Computers bool `json:"computers"`
	}
	if err := json.Unmarshal(c.expect(http.StatusOK, http.MethodGet, "/api/me", nil), &meReply); err != nil || !meReply.Computers {
		t.Fatalf("computers: %+v %v", meReply, err)
	}
	anonymous := newMountedClient(t, addr)
	anonymous.expect(http.StatusUnauthorized, http.MethodGet, "/api/me/nodes", nil)
	anonymous.expect(http.StatusUnauthorized, http.MethodPost, "/api/me/nodes/pairing", map[string]string{"password": mountedPassword})
	stranger := newMountedClient(t, addr)
	var invite struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(c.expect(http.StatusCreated, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/invites", me.workspace), map[string]string{"email": "member@example.com"}), &invite); err != nil {
		t.Fatal(err)
	}
	stranger.expect(http.StatusCreated, http.MethodPost, "/api/invites/accept", map[string]string{"token": invite.Token, "name": "Member", "password": mountedPassword})
	stranger.expect(http.StatusNotFound, http.MethodPost, "/node/connect", map[string]any{"protocol": 1, "version": "1"}, "Authorization", "Bearer "+strings.Repeat("A", 43))
	stranger.expect(http.StatusNotFound, http.MethodPost, "/node/pair", map[string]any{"code": "no-such-code", "name": "x", "protocol": 1})

	p := pairOnServer(t, c, me.workspace)
	stranger.expect(http.StatusNotFound, http.MethodDelete, fmt.Sprintf("/api/me/nodes/%d", p.node), nil)
	stranger.expect(http.StatusNotFound, http.MethodPost, fmt.Sprintf("/api/me/nodes/%d/confirm", p.node), map[string]any{"password": mountedPassword, "workspaces": []int64{me.workspace}})
	var theirs struct {
		Nodes []json.RawMessage `json:"nodes"`
	}
	if err := json.Unmarshal(stranger.expect(http.StatusOK, http.MethodGet, "/api/me/nodes", nil), &theirs); err != nil || len(theirs.Nodes) != 0 {
		t.Fatalf("another member's list: %v %v", theirs, err)
	}
	ticket := connectTicket(t, c, p)
	tunnel := joinTunnel(t, addr, p, ticket)
	select {
	case got := <-tunnel.probed:
		if !strings.HasPrefix(got, "GET /health ") || len(strings.Fields(got)) != 3 {
			t.Fatalf("the server's probe: %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the server never probed the node through the tunnel")
	}
	d := openDataDB(t, dir)
	if scalarOf(t, d, `SELECT last_seen_at FROM nodes WHERE id=?`, p.node) == 0 {
		t.Fatal("last_seen_at was not written")
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if !tunnel.closes(5 * time.Second) {
		t.Fatal("the tunnel stayed open after the server stopped")
	}
}

func TestTheServerStopsWithAnUnjoinedTicketAndAConnectStalledInItsBody(t *testing.T) {
	oldGrace, oldWait := shutdownGrace, handlerWait
	t.Cleanup(func() { shutdownGrace, handlerWait = oldGrace, oldWait })
	shutdownGrace, handlerWait = 300*time.Millisecond, 5*time.Second
	logs := captureLog(t)
	dir := t.TempDir()
	addr, stop := runMounted(t, mountedConfig(t, dir, true))
	c := newMountedClient(t, addr)
	token := setupTokenLine.FindStringSubmatch(logs.String())
	if token == nil {
		t.Fatal("no setup token")
	}
	me := signUp(t, c, token[1])
	p := pairOnServer(t, c, me.workspace)
	connectTicket(t, c, p)

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := fmt.Fprintf(conn, "POST /node/connect HTTP/1.1\r\nHost: %s\r\nAuthorization: %s\r\nContent-Type: application/json\r\nContent-Length: 40\r\nExpect: 100-continue\r\n\r\n", addr, p.bearer()); err != nil {
		t.Fatal(err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	status, err := reader.ReadString('\n')
	if err != nil || !strings.HasPrefix(status, "HTTP/1.1 100 ") {
		t.Fatalf("the handler never started reading the body: %q, %v", status, err)
	}
	if _, err := fmt.Fprint(conn, "{\"protocol\":"); err != nil {
		t.Fatal(err)
	}
	if err := stop(); err != nil {
		t.Fatalf("the server stopped with an error: %v", err)
	}
}

func TestACloseOfThePairedComputersThatDoesNotReturnKeepsTheDataLock(t *testing.T) {
	oldGrace, oldWait, oldClose := shutdownGrace, handlerWait, closeComputers
	t.Cleanup(func() { shutdownGrace, handlerWait, closeComputers = oldGrace, oldWait, oldClose })
	shutdownGrace, handlerWait = 50*time.Millisecond, 200*time.Millisecond
	release := make(chan struct{})
	closeComputers = func(svc *nodes.Service) error {
		<-release
		return svc.Close()
	}
	t.Cleanup(func() { close(release) })
	t.Cleanup(func() {
		heldLocksMu.Lock()
		defer heldLocksMu.Unlock()
		for _, f := range heldLocks {
			_ = f.Close()
		}
		heldLocks = nil
	})
	dir := filepath.Join(t.TempDir(), "data")
	_, stop := runMounted(t, mountedConfig(t, dir, true))
	err := stop()
	if !errors.Is(err, drain.ErrBusy) {
		t.Fatalf("run = %v, want it to report the paired computers still running", err)
	}
	if f, err := lockfile.DataDir(dir); err == nil {
		_ = f.Close()
		t.Fatal("run released the data directory's lock with the paired computers still running")
	}
}

func TestADataDirectoryUsedWithComputersOnStartsAndServesNothingWithThemOff(t *testing.T) {
	logs := captureLog(t)
	dir := t.TempDir()
	addr, stop := runMounted(t, mountedConfig(t, dir, true))
	c := newMountedClient(t, addr)
	token := setupTokenLine.FindStringSubmatch(logs.String())
	if token == nil {
		t.Fatal("no setup token")
	}
	signUp(t, c, token[1])
	c.expect(http.StatusCreated, http.MethodPost, "/api/me/nodes/pairing", map[string]string{"password": mountedPassword})
	d := openDataDB(t, dir)
	if scalarOf(t, d, `SELECT count(*) FROM scheduled_jobs WHERE kind='node.pairing-sweep'`) != 1 {
		t.Fatal("making a code did not arm the pairing sweep: the scheduler is not attached")
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}

	addr, stop = runMounted(t, mountedConfig(t, dir, false))
	c = newMountedClient(t, addr)
	c.expect(http.StatusOK, http.MethodPost, "/api/login", map[string]string{"email": "owner@example.com", "password": mountedPassword})
	var meReply struct {
		Computers bool `json:"computers"`
	}
	if err := json.Unmarshal(c.expect(http.StatusOK, http.MethodGet, "/api/me", nil), &meReply); err != nil || meReply.Computers {
		t.Fatalf("computers: %+v %v", meReply, err)
	}
	c.expect(http.StatusNotFound, http.MethodGet, "/api/me/nodes", nil)
	c.expect(http.StatusNotFound, http.MethodPost, "/api/me/nodes/pairing", map[string]string{"password": mountedPassword})
	c.expect(http.StatusMethodNotAllowed, http.MethodPost, "/node/pair", map[string]any{"code": "x"})
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

func TestTheSweepIsArmedAgainAtStartWhenItsJobWasLost(t *testing.T) {
	logs := captureLog(t)
	dir := t.TempDir()
	addr, stop := runMounted(t, mountedConfig(t, dir, true))
	c := newMountedClient(t, addr)
	token := setupTokenLine.FindStringSubmatch(logs.String())
	if token == nil {
		t.Fatal("no setup token")
	}
	signUp(t, c, token[1])
	c.expect(http.StatusCreated, http.MethodPost, "/api/me/nodes/pairing", map[string]string{"password": mountedPassword})
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	d := openDataDB(t, dir)
	if _, err := d.Exec(`DELETE FROM scheduled_jobs WHERE kind='node.pairing-sweep'`); err != nil {
		t.Fatal(err)
	}
	_, stop = runMounted(t, mountedConfig(t, dir, true))
	if scalarOf(t, d, `SELECT count(*) FROM scheduled_jobs WHERE kind='node.pairing-sweep'`) != 1 {
		t.Fatal("the pairing sweep was not armed again at start")
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}
