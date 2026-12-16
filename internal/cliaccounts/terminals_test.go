//go:build unix

package cliaccounts

import (
	"context"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"taskto.ai/taskto/internal/cliworker"
)

type testShell struct {
	owner cliworker.TerminalOwner
	ctx   context.Context
	end   context.CancelFunc
	input chan string
	size  chan cliworker.TerminalSize
}

func (s *testShell) ID() string                               { return "opaque-id" }
func (s *testShell) Done() <-chan struct{}                    { return s.ctx.Done() }
func (s *testShell) Close()                                   { s.end() }
func (s *testShell) Input(b []byte) error                     { s.input <- string(b); return nil }
func (s *testShell) Resize(size cliworker.TerminalSize) error { s.size <- size; return nil }
func (s *testShell) Read(ctx context.Context, pos int64) (int64, []byte, error) {
	if pos >= 0 && pos < 5 {
		return pos, []byte("hello")[pos:], nil
	}
	select {
	case <-ctx.Done():
		return 0, nil, ctx.Err()
	case <-s.Done():
		return 0, nil, io.EOF
	}
}

type terminalTest struct {
	*env
	url, path     string
	admin, person *client
	ws            int64
	opened        chan *testShell
	stop          context.CancelFunc
}

func terminalEnv(t *testing.T) *terminalTest {
	t.Helper()
	e := newEnv(t, Container, nil)
	ctx, stop := context.WithCancel(t.Context())
	t.Cleanup(stop)
	e.svc.EnableTerminals(ctx, true)
	e.svc.terminals.every = 20 * time.Millisecond
	opened := make(chan *testShell, 4)
	e.svc.terminals.dial = func(parent context.Context, o cliworker.TerminalOwner, size cliworker.TerminalSize) (terminalShell, error) {
		lifetime, end := context.WithCancel(parent)
		s := &testShell{o, lifetime, end, make(chan string, 2), make(chan cliworker.TerminalSize, 3)}
		opened <- s
		return s, nil
	}
	admin, ws := e.setup()
	person := e.invite(admin, ws, "member@example.com")
	server := httptest.NewServer(e.h)
	t.Cleanup(server.Close)
	return &terminalTest{e, server.URL, fmt.Sprintf("/api/workspaces/%d/terminals", ws), admin, person, ws, opened, stop}
}

func (e *terminalTest) dial(c *client, origin, authorization string) (*websocket.Conn, error) {
	e.t.Helper()
	cfg, err := websocket.NewConfig("ws"+strings.TrimPrefix(e.url, "http")+e.path+"/live", origin)
	if err != nil {
		e.t.Fatal(err)
	}
	if c != nil {
		cfg.Header.Set("Cookie", c.cookie.Name+"="+c.cookie.Value)
	}
	if authorization != "" {
		cfg.Header.Set("Authorization", authorization)
	}
	cfg.Header.Set("Sec-Fetch-Site", "same-origin")
	return websocket.DialConfig(cfg)
}

func (e *terminalTest) connect(c *client, op, id string, pos int64) (*websocket.Conn, TerminalEvent) {
	e.t.Helper()
	ws, err := e.dial(c, e.url, "")
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { ws.Close() })
	if err := ws.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		e.t.Fatal(err)
	}
	sendDesk(e.t, ws, terminalInput{Op: op, ID: id, After: pos, Cols: 80, Rows: 24})
	return ws, recvDesk(e.t, ws)
}
func sendDesk(t *testing.T, ws *websocket.Conn, in terminalInput) {
	t.Helper()
	if err := websocket.JSON.Send(ws, in); err != nil {
		t.Fatal(err)
	}
}
func recvDesk(t *testing.T, ws *websocket.Conn) TerminalEvent {
	t.Helper()
	var event TerminalEvent
	if err := websocket.JSON.Receive(ws, &event); err != nil {
		t.Fatal(err)
	}
	return event
}

func TestTerminalWebSocketAuthentication(t *testing.T) {
	e := terminalEnv(t)
	for _, bad := range []struct {
		user         *client
		origin, auth string
	}{
		{nil, e.url, ""}, {e.person, "https://other.example", ""}, {e.person, "https" + strings.TrimPrefix(e.url, "http"), ""}, {e.person, e.url, "Bearer another"}, {e.person, e.url + "/path", ""},
	} {
		if ws, err := e.dial(bad.user, bad.origin, bad.auth); err == nil {
			ws.Close()
			t.Fatal("accepted invalid handshake")
		}
	}
	e.path = "/api/workspaces/987654/terminals"
	if ws, err := e.dial(e.person, e.url, ""); err == nil {
		ws.Close()
		t.Fatal("accepted another workspace")
	}
	if len(e.opened) != 0 {
		t.Fatal("unexpected open")
	}
}

func TestTerminalWebSocketOwnerReplayAndClose(t *testing.T) {
	e := terminalEnv(t)
	ws, event := e.connect(e.person, "open", "", 0)
	if event.Type != "ready" {
		t.Fatal(event)
	}
	shell := <-e.opened
	if shell.owner.Account != e.acct(e.person.id) || shell.owner.Login == "" {
		t.Fatal("unverified owner")
	}
	if out := recvDesk(t, ws); string(out.Data) != "hello" {
		t.Fatal(out)
	}
	sendDesk(t, ws, terminalInput{Op: "input", Data: "\x03"})
	select {
	case input := <-shell.input:
		if input != "\x03" {
			t.Fatal(input)
		}
	case <-time.After(time.Second):
		t.Fatal("input lost")
	}
	ws.Close()
	otherLogin := &client{e: e.env}
	expect(t, otherLogin.do("POST", "/api/login", map[string]string{"email": "member@example.com", "password": password}), 200)
	for _, wrong := range []*client{e.admin, otherLogin} {
		if list := decode[TerminalList](t, wrong.do("GET", e.path, nil)); len(list.IDs) != 0 {
			t.Fatal(list)
		}
		if _, reply := e.connect(wrong, "attach", event.ID, 1); reply.Type != "gone" {
			t.Fatal(reply)
		}
	}
	if list := decode[TerminalList](t, e.person.do("GET", e.path, nil)); len(list.IDs) != 1 || list.IDs[0] != event.ID {
		t.Fatal(list)
	}
	again, ready := e.connect(e.person, "attach", event.ID, 2)
	if ready.Type != "ready" || ready.ID != event.ID {
		t.Fatal(ready)
	}
	if out := recvDesk(t, again); out.Start != 2 || string(out.Data) != "llo" {
		t.Fatal(out)
	}
	sendDesk(t, again, terminalInput{Op: "resize", Rows: 32, Cols: 90})
	for _, rows := range []uint16{24, 32} {
		select {
		case size := <-shell.size:
			if size.Rows != rows {
				t.Fatal(size)
			}
		case <-time.After(time.Second):
			t.Fatal("resize lost")
		}
	}
	sendDesk(t, again, terminalInput{Op: "close"})
	select {
	case <-shell.Done():
	case <-time.After(time.Second):
		t.Fatal("still open")
	}
}

func TestTerminalRevocation(t *testing.T) {
	for _, cause := range []string{"logout", "disable", "membership", "policy", "shutdown"} {
		for _, detach := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s-detached-%t", cause, detach), func(t *testing.T) {
				e := terminalEnv(t)
				ws, ev := e.connect(e.person, "open", "", 0)
				if ev.Type != "ready" {
					t.Fatal(ev)
				}
				shell := <-e.opened
				recvDesk(t, ws)
				if detach {
					ws.Close()
				}
				switch cause {
				case "logout":
					expect(t, e.person.do("POST", "/api/logout", struct{}{}), 204)
				case "disable":
					expect(t, e.admin.do("POST", fmt.Sprintf("/api/workspaces/%d/members/%d/disable", e.ws, e.person.id), struct{}{}), 204)
				case "membership":
					expect(t, e.admin.do("DELETE", fmt.Sprintf("/api/workspaces/%d/members/%d", e.ws, e.person.id), nil), 204)
				case "policy":
					if _, err := e.db.ExecContext(t.Context(), "INSERT INTO cli_member_modes(workspace_id,user_id,mode) VALUES(?,?,?)", e.ws, e.person.id, SharedOnly); err != nil {
						t.Fatal(err)
					}
				case "shutdown":
					e.stop()
				}
				select {
				case <-shell.Done():
				case <-time.After(2 * time.Second):
					t.Fatal("shell survived revocation")
				}
				if !detach {
					if err := websocket.JSON.Receive(ws, &ev); err == nil || strings.Contains(err.Error(), "timeout") {
						t.Fatalf("socket survived %v", err)
					}
				}
			})
		}
	}
}

func TestTerminalDisabledWithoutContainerOptIn(t *testing.T) {
	for _, mode := range []Mode{Off, Local, LocalUnsafe, Container} {
		e := newEnv(t, mode, nil)
		if mode != Container {
			e.svc.EnableTerminals(t.Context(), true)
		}
		admin, workspace := e.setup()
		rec := admin.do("GET", fmt.Sprintf("/api/workspaces/%d/terminals", workspace), nil)
		expect(t, rec, 200)
		if got := decode[TerminalList](t, rec); got.Enabled || len(got.IDs) != 0 {
			t.Fatal(got)
		}
	}
}

type blockedInputShell struct {
	terminalShell
	entered, release chan struct{}
}

func (s *blockedInputShell) Input([]byte) error {
	close(s.entered)
	<-s.release
	return nil
}

func TestTerminalCloseDrainsInput(t *testing.T) {
	e := terminalEnv(t)
	h := e.svc.terminals
	dial := h.dial
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	h.dial = func(ctx context.Context, owner cliworker.TerminalOwner, size cliworker.TerminalSize) (terminalShell, error) {
		sh, err := dial(ctx, owner, size)
		return &blockedInputShell{sh, entered, release}, err
	}
	ws, ev := e.connect(e.person, "open", "", 0)
	if ev.Type != "ready" {
		t.Fatal(ev)
	}
	shell := <-e.opened
	recvDesk(t, ws)
	sendDesk(t, ws, terminalInput{Op: "input", Data: "x"})
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("input never reached shell")
	}
	done := make(chan struct{})
	go func() {
		e.svc.Close()
		close(done)
	}()
	select {
	case <-shell.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("shell was not stopped")
	}
	select {
	case <-done:
		t.Fatal("closed before terminal input returned")
	case <-time.After(50 * time.Millisecond):
	}
	unblock()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("service did not finish closing")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.running) != 0 {
		t.Fatal("terminal still registered after shutdown")
	}
}
