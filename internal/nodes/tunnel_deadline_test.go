package nodes

import (
	"bufio"
	"context"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type pipeHijacker struct {
	*httptest.ResponseRecorder
	conn net.Conn
}

func (p pipeHijacker) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return p.conn, bufio.NewReadWriter(bufio.NewReader(p.conn), bufio.NewWriter(p.conn)), nil
}

func (e *tunnelEnv) upgradeRequest(ticket string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/node/tunnel", nil)
	req.RemoteAddr = "127.0.0.1:4000"
	req.Header.Set("Authorization", "Bearer "+e.node.Credential)
	req.Header.Set("X-Taskto-Tunnel-Ticket", ticket)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 16))))
	return req
}

func TestAnUpgradeThatCannotBeWrittenEndsAtTheDeadlineAndKeepsTheTicket(t *testing.T) {
	e := newTunnelEnv(t, envOptions{tweak: func(s *Service) { s.upgradeWait = 150 * time.Millisecond }})
	ticket := e.ticket(e.node.Credential)
	server, client := net.Pipe()
	t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
	done := make(chan struct{})
	go func() {
		e.h.ServeHTTP(pipeHijacker{httptest.NewRecorder(), server}, e.upgradeRequest(ticket))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("an upgrade whose reply is never read was held past its write deadline")
	}
	if len(e.s.upgrades) != 0 {
		t.Fatal("the upgrade slot was kept")
	}
	ws, err := e.dial(e.node.Credential, ticket)
	if err != nil {
		t.Fatalf("the ticket was spent by an upgrade that could not be written: %v", err)
	}
	e.serveNode(ws, healthy())
	eventually(t, "the tunnel to answer", func() bool { return e.s.Client(1, e.node.NodeID) != nil })
}

func TestACompletedUpgradeHasNoDeadlineLeft(t *testing.T) {
	e := newTunnelEnv(t, envOptions{tweak: func(s *Service) { s.upgradeWait = 150 * time.Millisecond }})
	e.upHealthy(1, e.node.NodeID, e.node.Credential, healthy())
	time.Sleep(500 * time.Millisecond)
	cc := e.s.Client(1, e.node.NodeID)
	if cc == nil {
		t.Fatal("the tunnel ended after the upgrade's deadline")
	}
	if err := fetchHealth(t.Context(), cc, time.Second); err != nil {
		t.Fatalf("the tunnel stopped writing after the upgrade's deadline: %v", err)
	}
}

type deadlineFailConn struct {
	net.Conn
	calls  int
	failAt int
}

func (c *deadlineFailConn) SetDeadline(t time.Time) error {
	c.calls++
	if c.calls == c.failAt {
		return net.ErrClosed
	}
	return c.Conn.SetDeadline(t)
}

func TestAnUpgradeWhoseDeadlineCannotBeSetOrClearedFailsAndKeepsTheTicket(t *testing.T) {
	for name, failAt := range map[string]int{"set": 1, "clear": 2} {
		t.Run(name, func(t *testing.T) {
			e := newTunnelEnv(t)
			ticket := e.ticket(e.node.Credential)
			server, client := net.Pipe()
			t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
			go func() { _, _ = io.Copy(io.Discard, client) }()
			done := make(chan struct{})
			go func() {
				e.h.ServeHTTP(pipeHijacker{httptest.NewRecorder(), &deadlineFailConn{Conn: server, failAt: failAt}}, e.upgradeRequest(ticket))
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("the upgrade was held")
			}
			if entry := e.s.reg.Current(e.node.NodeID); entry == nil || entry.Conn() != nil {
				t.Fatal("a failed upgrade joined its slot")
			}
			if len(e.s.upgrades) != 0 {
				t.Fatal("the upgrade slot was kept")
			}
			ws, err := e.dial(e.node.Credential, ticket)
			if err != nil {
				t.Fatalf("the ticket was spent: %v", err)
			}
			e.serveNode(ws, healthy())
			eventually(t, "the tunnel to answer", func() bool { return e.s.Client(1, e.node.NodeID) != nil })
		})
	}
}

func TestABlockedUpgradeEndsWhenItsReservationEnds(t *testing.T) {
	e := newTunnelEnv(t, envOptions{tweak: func(s *Service) { s.upgradeWait = time.Hour }})
	ticket := e.ticket(e.node.Credential)
	server, client := net.Pipe()
	t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
	done := make(chan struct{})
	go func() {
		e.h.ServeHTTP(pipeHijacker{httptest.NewRecorder(), server}, e.upgradeRequest(ticket))
		close(done)
	}()
	eventually(t, "the upgrade to claim its ticket", func() bool {
		e.s.reg.mu.Lock()
		defer e.s.reg.mu.Unlock()
		return e.s.reg.entries[e.node.NodeID].claimed
	})
	if err := e.s.reg.CloseNode(e.node.NodeID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("a blocked upgrade outlived its reservation")
	}
	if len(e.s.upgrades) != 0 {
		t.Fatal("the upgrade slot was kept")
	}
}

func TestABlockedUpgradeEndsWhenTheServerDrains(t *testing.T) {
	e := newTunnelEnv(t, envOptions{tweak: func(s *Service) { s.upgradeWait = time.Hour }})
	ticket := e.ticket(e.node.Credential)
	server, client := net.Pipe()
	t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		e.h.ServeHTTP(pipeHijacker{httptest.NewRecorder(), server}, e.upgradeRequest(ticket).WithContext(ctx))
		close(done)
	}()
	eventually(t, "the upgrade to claim its ticket", func() bool {
		e.s.reg.mu.Lock()
		defer e.s.reg.mu.Unlock()
		return e.s.reg.entries[e.node.NodeID].claimed
	})
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("a blocked upgrade outlived the drain")
	}
}
