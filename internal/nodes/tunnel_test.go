package nodes

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"taskto.ai/taskto/internal/drain"
)

func TestTunnelAnswersHealthRecordsTheConnectionAndIsTheOwnersAlone(t *testing.T) {
	e := newTunnelEnv(t)
	id := e.node.NodeID
	if e.lastSeen(id) != nil || e.lastAddress(id) != nil {
		t.Fatal("a node that never connected has a connection record")
	}
	e.upHealthy(1, id, e.node.Credential, healthy())
	cc := e.s.Client(1, id)
	if err := fetchHealth(t.Context(), cc, time.Second); err != nil {
		t.Fatal(err)
	}
	if e.s.Client(2, id) != nil || e.s.Client(1, id+1) != nil {
		t.Fatal("another person's or another node's key reached the tunnel")
	}
	if got := e.lastAddress(id); got == nil || *got != "127.0.0.1" {
		t.Fatalf("last address: %v", got)
	}
	if got := e.lastSeen(id); got == nil || *got != clockBase.UnixMilli() {
		t.Fatalf("last seen: %v", got)
	}
	e.advance(2 * time.Minute)
	want := clockBase.Add(2 * time.Minute).UnixMilli()
	eventually(t, "the keepalive to write the time", func() bool { s := e.lastSeen(id); return s != nil && *s >= want })
}

func TestConnectRefusesEveryoneButAConfirmedActiveNodeWithAWorkspace(t *testing.T) {
	garbage := strings.Repeat("a", credentialLength)
	for _, tc := range []struct {
		name       string
		credential func(e *tunnelEnv) string
		prepare    func(e *tunnelEnv)
		body       string
		headers    []string
		status     int
		code       string
	}{
		{name: "no credential", credential: func(*tunnelEnv) string { return "" }, status: 404},
		{name: "unknown credential", credential: func(*tunnelEnv) string { return garbage }, status: 404},
		{name: "access token shape", credential: func(*tunnelEnv) string { return "ttp_" + garbage[:credentialLength-4] }, status: 404},
		{name: "session cookie alone", credential: func(*tunnelEnv) string { return "" }, headers: []string{"Cookie", "__Host-taskto_session=session1"}, status: 404},
		{name: "pending node", credential: func(e *tunnelEnv) string { return e.pair(1, "192.0.2.9:1").Credential }, status: 403, code: "node_no_workspaces"},
		{name: "removed node", prepare: func(e *tunnelEnv) {
			if err := e.s.Revoke(t.Context(), 1, e.node.NodeID); err != nil {
				t.Fatal(err)
			}
		}, status: 403, code: "node_revoked"},
		{name: "disabled owner", prepare: func(e *tunnelEnv) {
			mustExec(t, e.s.db, `UPDATE users SET disabled_at='2026-01-01T00:00:00Z' WHERE id=1`)
		}, status: 403, code: "nodes_disabled"},
		{name: "owner being deleted", prepare: func(e *tunnelEnv) {
			mustExec(t, e.s.db, `INSERT INTO account_deletions(user_id,requested_at,purge_at) VALUES(1,'2026-01-01T00:00:00Z','2026-02-01T00:00:00Z')`)
		}, status: 403, code: "nodes_disabled"},
		{name: "no workspace", prepare: func(e *tunnelEnv) { mustExec(t, e.s.db, `DELETE FROM node_workspaces`) }, status: 403, code: "node_no_workspaces"},
		{name: "origin", headers: []string{"Origin", "https://example.test"}, status: 404},
		{name: "empty origin", headers: []string{"Origin", ""}, status: 404},
		{name: "form content type", headers: []string{"Content-Type", "application/x-www-form-urlencoded"}, status: 400, code: "invalid_json"},
		{name: "unknown field", body: `{"protocol":1,"version":"1","extra":1}`, status: 400, code: "invalid_json"},
		{name: "not an object", body: `[1]`, status: 400, code: "invalid_json"},
		{name: "another protocol", body: `{"protocol":2,"version":"1"}`, status: 426, code: "node_protocol"},
		{name: "another protocol, unknown credential", credential: func(*tunnelEnv) string { return garbage }, body: `{"protocol":2,"version":"1"}`, status: 404},
		{name: "another protocol, pending node", credential: func(e *tunnelEnv) string { return e.pair(1, "192.0.2.9:1").Credential }, body: `{"protocol":2,"version":"1"}`, status: 403, code: "node_no_workspaces"},
		{name: "another protocol, removed node", prepare: func(e *tunnelEnv) {
			if err := e.s.Revoke(t.Context(), 1, e.node.NodeID); err != nil {
				t.Fatal(err)
			}
		}, body: `{"protocol":2,"version":"1"}`, status: 403, code: "node_revoked"},
		{name: "another protocol, disabled owner", prepare: func(e *tunnelEnv) {
			mustExec(t, e.s.db, `UPDATE users SET disabled_at='2026-01-01T00:00:00Z' WHERE id=1`)
		}, body: `{"protocol":2,"version":"1"}`, status: 403, code: "nodes_disabled"},
		{name: "another protocol, owner being deleted", prepare: func(e *tunnelEnv) {
			mustExec(t, e.s.db, `INSERT INTO account_deletions(user_id,requested_at,purge_at) VALUES(1,'2026-01-01T00:00:00Z','2026-02-01T00:00:00Z')`)
		}, body: `{"protocol":2,"version":"1"}`, status: 403, code: "nodes_disabled"},
		{name: "another protocol, no workspace", prepare: func(e *tunnelEnv) { mustExec(t, e.s.db, `DELETE FROM node_workspaces`) }, body: `{"protocol":2,"version":"1"}`, status: 403, code: "node_no_workspaces"},
		{name: "bad media type, removed node", prepare: func(e *tunnelEnv) {
			if err := e.s.Revoke(t.Context(), 1, e.node.NodeID); err != nil {
				t.Fatal(err)
			}
		}, headers: []string{"Content-Type", "text/plain"}, status: 403, code: "node_revoked"},
		{name: "origin, removed node", prepare: func(e *tunnelEnv) {
			if err := e.s.Revoke(t.Context(), 1, e.node.NodeID); err != nil {
				t.Fatal(err)
			}
		}, headers: []string{"Origin", "https://example.test"}, status: 404},
		{name: "empty origin, removed node", prepare: func(e *tunnelEnv) {
			if err := e.s.Revoke(t.Context(), 1, e.node.NodeID); err != nil {
				t.Fatal(err)
			}
		}, headers: []string{"Origin", ""}, status: 404},
		{name: "removed node with another account's identity", prepare: func(e *tunnelEnv) {
			if err := e.s.Revoke(t.Context(), 1, e.node.NodeID); err != nil {
				t.Fatal(err)
			}
			mustExec(t, e.s.db, `UPDATE nodes SET identity=(SELECT cli_identity FROM users WHERE id=2) WHERE id=?`, e.node.NodeID)
		}, status: 404},
		{name: "removed node of a disabled owner", prepare: func(e *tunnelEnv) {
			if err := e.s.Revoke(t.Context(), 1, e.node.NodeID); err != nil {
				t.Fatal(err)
			}
			mustExec(t, e.s.db, `UPDATE users SET disabled_at='2026-01-01T00:00:00Z' WHERE id=1`)
		}, status: 403, code: "node_revoked"},
		{name: "rejected pending node", credential: func(e *tunnelEnv) string {
			p := e.pair(1, "192.0.2.9:1")
			if err := e.s.Revoke(t.Context(), 1, p.NodeID); err != nil {
				t.Fatal(err)
			}
			return p.Credential
		}, status: 403, code: "node_revoked"},
		{name: "pending node of a disabled owner", credential: func(e *tunnelEnv) string {
			p := e.pair(1, "192.0.2.9:1")
			mustExec(t, e.s.db, `UPDATE users SET disabled_at='2026-01-01T00:00:00Z' WHERE id=1`)
			return p.Credential
		}, status: 404},
		{name: "disabled owner and no workspace", prepare: func(e *tunnelEnv) {
			mustExec(t, e.s.db, `UPDATE users SET disabled_at='2026-01-01T00:00:00Z' WHERE id=1`)
			mustExec(t, e.s.db, `DELETE FROM node_workspaces`)
		}, status: 403, code: "nodes_disabled"},
		{name: "disabled owner with another account's identity", prepare: func(e *tunnelEnv) {
			mustExec(t, e.s.db, `UPDATE users SET disabled_at='2026-01-01T00:00:00Z' WHERE id=1`)
			mustExec(t, e.s.db, `UPDATE nodes SET identity=(SELECT cli_identity FROM users WHERE id=2) WHERE id=?`, e.node.NodeID)
		}, status: 404},
		{name: "identity of another account", prepare: func(e *tunnelEnv) {
			mustExec(t, e.s.db, `UPDATE nodes SET identity=(SELECT cli_identity FROM users WHERE id=2) WHERE id=?`, e.node.NodeID)
		}, status: 404},
		{name: "another protocol, identity of another account", prepare: func(e *tunnelEnv) {
			mustExec(t, e.s.db, `UPDATE nodes SET identity=(SELECT cli_identity FROM users WHERE id=2) WHERE id=?`, e.node.NodeID)
		}, body: `{"protocol":2,"version":"1"}`, status: 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newTunnelEnv(t)
			if tc.prepare != nil {
				tc.prepare(e)
			}
			credential := e.node.Credential
			if tc.credential != nil {
				credential = tc.credential(e)
			}
			body := tc.body
			if body == "" {
				body = connectBody
			}
			got := e.post(credential, body, tc.headers...)
			if got.status != tc.status || (tc.code != "" && !strings.Contains(got.body, `"`+tc.code+`"`)) {
				t.Fatalf("%d %s", got.status, got.body)
			}
			if !e.gone(e.node.NodeID) || e.lastSeen(e.node.NodeID) != nil || e.lastAddress(e.node.NodeID) != nil {
				t.Fatal("a refused connect left a reservation or a connection record")
			}
		})
	}
}

func TestTunnelUpgradeRefusalsChangeNothingAndTheSuccessChangesOnlyTheConnection(t *testing.T) {
	e := newTunnelEnv(t, envOptions{tweak: func(s *Service) { s.poll = time.Hour }})
	other := e.secondNode()
	ticket := e.ticket(e.node.Credential)
	otherTicket := e.ticket(other.Credential)
	before := e.snapshot()
	for _, tc := range []struct {
		name               string
		credential, ticket string
		headers            []string
	}{
		{"no ticket", e.node.Credential, "", nil},
		{"unknown ticket", e.node.Credential, "AAAAAAAAAAAAAAAAAAAAAA", nil},
		{"another node's ticket", e.node.Credential, otherTicket, nil},
		{"another node's credential", other.Credential, ticket, nil},
		{"no credential", "", ticket, nil},
		{"a browser's origin", e.node.Credential, ticket, []string{"Origin", "https://example.test"}},
		{"an access token", "ttp_" + strings.Repeat("a", credentialLength-4), ticket, nil},
	} {
		if ws, err := e.dial(tc.credential, tc.ticket, tc.headers...); err == nil {
			_ = ws.Close()
			t.Fatalf("%s: upgraded", tc.name)
		}
		if e.snapshot() != before || e.holdsAClaim() {
			t.Fatalf("%s: a refused upgrade changed state", tc.name)
		}
	}
	req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/node/tunnel", nil)
	req.Header.Set("Authorization", "Bearer "+e.node.Credential)
	req.Header.Set("X-Taskto-Tunnel-Ticket", ticket)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || e.snapshot() != before || e.holdsAClaim() {
		t.Fatalf("a GET that is no upgrade: %d", resp.StatusCode)
	}
	ws, err := e.dial(e.node.Credential, ticket)
	if err != nil {
		t.Fatalf("the ticket was spent by refused attempts: %v", err)
	}
	n := e.serveNode(ws, healthy())
	eventually(t, "the tunnel to answer", func() bool { return e.s.Client(1, e.node.NodeID) != nil })
	if after := e.snapshot(); after != before {
		t.Fatalf("a successful upgrade changed more than the connection:\n%s\n%s", before, after)
	}
	if second, err := e.dial(e.node.Credential, ticket); err == nil {
		_ = second.Close()
		t.Fatal("a spent ticket upgraded again")
	}
	if n.closed() || e.s.Client(1, e.node.NodeID) == nil {
		t.Fatal("a second join hurt the live tunnel")
	}
}

func TestARefusalOfAnUpgradeIsNeverSeenBeforeItsClaimIsGivenBack(t *testing.T) {
	e := newTunnelEnv(t)
	ticket := e.ticket(e.node.Credential)
	before := e.snapshot()
	p := e.pauseAt("unclaiming")
	answered := make(chan int, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/node/tunnel", nil)
		req.Header.Set("Authorization", "Bearer "+e.node.Credential)
		req.Header.Set("X-Taskto-Tunnel-Ticket", ticket)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			answered <- 0
			return
		}
		_ = resp.Body.Close()
		answered <- resp.StatusCode
	}()
	p.wait(t)
	select {
	case status := <-answered:
		t.Fatalf("the refusal (%d) was sent while the ticket was still claimed", status)
	case <-time.After(300 * time.Millisecond):
	}
	e.resume("unclaiming", p)
	if status := <-answered; status != http.StatusBadRequest {
		t.Fatalf("a GET that is no upgrade: %d", status)
	}
	if after := e.snapshot(); after != before || e.holdsAClaim() {
		t.Fatalf("the refused upgrade left state behind:\n%s\n%s", before, after)
	}
	ws, err := e.dial(e.node.Credential, ticket)
	if err != nil {
		t.Fatalf("the ticket was still claimed when the refusal was seen: %v", err)
	}
	e.serveNode(ws, healthy())
	eventually(t, "the tunnel to answer", func() bool { return e.s.Client(1, e.node.NodeID) != nil })
}

func TestARefusedHandlerThatEndsLateTakesNothingFromTheNextDial(t *testing.T) {
	e := newTunnelEnv(t)
	id := e.node.NodeID
	ticket := e.ticket(e.node.Credential)
	ending := e.pauseAt("handler-ending")
	status := make(chan int, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/node/tunnel", nil)
		req.Header.Set("Authorization", "Bearer "+e.node.Credential)
		req.Header.Set("X-Taskto-Tunnel-Ticket", ticket)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			status <- 0
			return
		}
		_ = resp.Body.Close()
		status <- resp.StatusCode
	}()
	ending.wait(t)
	if got := <-status; got != http.StatusBadRequest {
		t.Fatalf("a GET that is no upgrade: %d", got)
	}
	if e.holdsAClaim() {
		t.Fatalf("the refusal was seen while its handler still held the claim or a slot")
	}
	claimed := e.pauseAt("claimed")
	retry := make(chan *websocket.Conn, 1)
	go func() { ws, _ := e.dial(e.node.Credential, ticket); retry <- ws }()
	claimed.wait(t)
	if !e.claimed(id) {
		t.Fatal("the retry did not take the claim")
	}
	ended := e.pauseAt("handler-ended")
	e.resume("handler-ending", ending)
	ended.wait(t)
	if !e.claimed(id) {
		t.Fatal("the refused handler's late cleanup cleared the retry's claim")
	}
	e.resume("handler-ended", ended)
	e.resume("claimed", claimed)
	ws := <-retry
	if ws == nil {
		t.Fatal("the retry was refused")
	}
	e.serveNode(ws, healthy())
	eventually(t, "the tunnel to answer", func() bool { return e.s.Client(1, id) != nil })
}

func TestTheHandoffOfUpgradesIsBoundedAndARefusedTicketStaysUsable(t *testing.T) {
	e := newTunnelEnv(t)
	ticket := e.ticket(e.node.Credential)
	held := 0
	for {
		select {
		case e.s.upgrades <- struct{}{}:
			held++
			continue
		default:
		}
		break
	}
	if held != 64 {
		t.Fatalf("%d upgrades could be handed over at once", held)
	}
	if ws, err := e.dial(e.node.Credential, ticket); err == nil {
		_ = ws.Close()
		t.Fatal("an upgrade past the bound was admitted")
	}
	req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/node/tunnel", nil)
	req.Header.Set("Authorization", "Bearer "+e.node.Credential)
	req.Header.Set("X-Taskto-Tunnel-Ticket", ticket)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests || !strings.Contains(string(body), `"bad_request"`) {
		t.Fatalf("past the bound: %d %s", resp.StatusCode, body)
	}
	<-e.s.upgrades
	ws, err := e.dial(e.node.Credential, ticket)
	if err != nil {
		t.Fatalf("the ticket was spent by a refused upgrade: %v", err)
	}
	e.serveNode(ws, healthy())
	eventually(t, "the tunnel to answer", func() bool { return e.s.Client(1, e.node.NodeID) != nil })
}

func TestOnlyOneUpgradeOfATicketIsClaimedAtATime(t *testing.T) {
	e := newTunnelEnv(t)
	ticket := e.ticket(e.node.Credential)
	p := e.pauseAt("claimed")
	first := make(chan *websocket.Conn, 1)
	go func() { ws, _ := e.dial(e.node.Credential, ticket); first <- ws }()
	p.wait(t)
	second := make(chan error, 1)
	go func() {
		ws, err := e.dial(e.node.Credential, ticket)
		if err == nil {
			_ = ws.Close()
		}
		second <- err
	}()
	select {
	case err := <-second:
		if err == nil {
			t.Fatal("a second upgrade of a claimed ticket succeeded")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a second upgrade of a claimed ticket was admitted to the handoff")
	}
	e.resume("claimed", p)
	ws := <-first
	if ws == nil {
		t.Fatal("the claim holder's upgrade failed")
	}
	e.serveNode(ws, healthy())
	eventually(t, "the tunnel to answer", func() bool { return e.s.Client(1, e.node.NodeID) != nil })
}

func TestACredentialIsExactlyOneBearerHeader(t *testing.T) {
	e := newTunnelEnv(t)
	for name, header := range map[string][]string{
		"two headers": {"Bearer " + e.node.Credential, "Bearer " + e.node.Credential},
		"basic":       {"Basic " + e.node.Credential},
	} {
		req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/node/connect", strings.NewReader(connectBody))
		req.Header.Set("Content-Type", "application/json")
		for _, v := range header {
			req.Header.Add("Authorization", v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != 404 || !e.gone(e.node.NodeID) {
			t.Fatalf("%s: %d", name, resp.StatusCode)
		}
	}
}

func TestOneTunnelPerNode(t *testing.T) {
	t.Run("a healthy tunnel is kept and its address is not overwritten", func(t *testing.T) {
		e := newTunnelEnv(t)
		id := e.node.NodeID
		n := e.upHealthy(1, id, e.node.Credential, healthy())
		mustExec(t, e.s.db, `UPDATE nodes SET last_address='kept'`)
		if got := e.post(e.node.Credential, connectBody); got.status != 409 || !strings.Contains(got.body, "node_tunnel_busy") {
			t.Fatalf("%d %s", got.status, got.body)
		}
		if a := e.lastAddress(id); a == nil || *a != "kept" || n.closed() || e.s.Client(1, id) == nil {
			t.Fatal("a refused second connect touched the live tunnel")
		}
	})
	t.Run("a tunnel that stops answering is replaced", func(t *testing.T) {
		e := newTunnelEnv(t)
		id := e.node.NodeID
		var broken atomic.Bool
		old := e.upHealthy(1, id, e.node.Credential, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if broken.Load() {
				http.Error(w, "no", 500)
				return
			}
			_, _ = io.WriteString(w, goodHealth)
		}))
		broken.Store(true)
		ticket := e.ticket(e.node.Credential)
		eventually(t, "the old tunnel to close", old.closed)
		ws, err := e.dial(e.node.Credential, ticket)
		if err != nil {
			t.Fatal(err)
		}
		e.serveNode(ws, healthy())
		eventually(t, "the new tunnel to answer", func() bool { return e.s.Client(1, id) != nil })
	})
	t.Run("a reservation that has not joined yet is kept", func(t *testing.T) {
		e := newTunnelEnv(t)
		ticket := e.ticket(e.node.Credential)
		if got := e.post(e.node.Credential, connectBody); got.status != 409 {
			t.Fatalf("%d %s", got.status, got.body)
		}
		ws, err := e.dial(e.node.Credential, ticket)
		if err != nil {
			t.Fatalf("the first ticket was lost: %v", err)
		}
		e.serveNode(ws, healthy())
	})
	t.Run("a tunnel that has joined and not answered yet is kept", func(t *testing.T) {
		e := newTunnelEnv(t, envOptions{tweak: func(s *Service) { s.health = 2 * time.Second }})
		release := make(chan struct{})
		defer close(release)
		e.up(e.node.Credential, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-release }))
		eventually(t, "the node to join", func() bool { c := e.s.reg.Current(e.node.NodeID); return c != nil && c.Conn() != nil })
		if got := e.post(e.node.Credential, connectBody); got.status != 409 {
			t.Fatalf("%d %s", got.status, got.body)
		}
		if e.gone(e.node.NodeID) {
			t.Fatal("the initializing tunnel was replaced")
		}
	})
	t.Run("two connects against one dead tunnel make one replacement", func(t *testing.T) {
		e := newTunnelEnv(t)
		id := e.node.NodeID
		var broken atomic.Bool
		e.upHealthy(1, id, e.node.Credential, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if broken.Load() {
				http.Error(w, "no", 500)
				return
			}
			_, _ = io.WriteString(w, goodHealth)
		}))
		broken.Store(true)
		var created atomic.Int32
		var wg sync.WaitGroup
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if r := e.post(e.node.Credential, connectBody); r.status == 201 {
					created.Add(1)
				} else if r.status != 409 {
					t.Errorf("%d %s", r.status, r.body)
				}
			}()
		}
		wg.Wait()
		if created.Load() != 1 {
			t.Fatalf("%d replacements", created.Load())
		}
	})
}

func TestEveryEndOfAccessEndsTheTunnelAndAReconnectIsRefusedOrWorks(t *testing.T) {
	for _, tc := range []struct {
		name      string
		end       func(e *tunnelEnv, n *liveNode)
		reconnect int
	}{
		{"the person removes it", func(e *tunnelEnv, n *liveNode) {
			if err := e.s.Revoke(t.Context(), 1, e.node.NodeID); err != nil {
				t.Fatal(err)
			}
			if !e.gone(e.node.NodeID) {
				t.Fatal("removal returned before the tunnel closed")
			}
		}, 403},
		{"the owner is disabled", func(e *tunnelEnv, n *liveNode) {
			mustExec(t, e.s.db, `UPDATE users SET disabled_at='2026-01-01T00:00:00Z' WHERE id=1`)
		}, 403},
		{"the owner asks to be deleted", func(e *tunnelEnv, n *liveNode) {
			mustExec(t, e.s.db, `INSERT INTO account_deletions(user_id,requested_at,purge_at) VALUES(1,'2026-01-01T00:00:00Z','2026-02-01T00:00:00Z')`)
		}, 403},
		{"the last workspace goes", func(e *tunnelEnv, n *liveNode) { mustExec(t, e.s.db, `DELETE FROM node_workspaces`) }, 403},
		{"the row is gone", func(e *tunnelEnv, n *liveNode) { mustExec(t, e.s.db, `DELETE FROM nodes`) }, 404},
		{"the node hangs up", func(e *tunnelEnv, n *liveNode) { _ = n.ws.Close() }, 201},
		{"the service closes", func(e *tunnelEnv, n *liveNode) {
			if err := e.s.Close(); err != nil {
				t.Fatal(err)
			}
		}, 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newTunnelEnv(t)
			n := e.upHealthy(1, e.node.NodeID, e.node.Credential, healthy())
			tc.end(e, n)
			eventually(t, "the registry to be empty", func() bool { return e.gone(e.node.NodeID) })
			eventually(t, "the node's side to close", n.closed)
			if e.s.Client(1, e.node.NodeID) != nil {
				t.Fatal("a closed tunnel still has a client")
			}
			if got := e.post(e.node.Credential, connectBody); got.status != tc.reconnect {
				t.Fatalf("reconnect: %d %s", got.status, got.body)
			}
		})
	}
}

func TestAnotherPersonsRemovalAndKeyDoNotTouchATunnel(t *testing.T) {
	e := newTunnelEnv(t)
	other := e.secondNode()
	e.upHealthy(1, e.node.NodeID, e.node.Credential, healthy())
	n2 := e.upHealthy(2, other.NodeID, other.Credential, healthy())
	if err := e.s.Revoke(t.Context(), 1, other.NodeID); err == nil {
		t.Fatal("a person removed another person's computer")
	}
	if err := e.s.Revoke(t.Context(), 1, e.node.NodeID); err != nil {
		t.Fatal(err)
	}
	if n2.closed() || e.s.Client(2, other.NodeID) == nil || e.s.Client(1, other.NodeID) != nil {
		t.Fatal("the other person's tunnel was touched or exposed")
	}
}

func TestRemovalFencesEveryEarlierAdmission(t *testing.T) {
	revoke := func(e *tunnelEnv) {
		if err := e.s.Revoke(t.Context(), 1, e.node.NodeID); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("a connect paused after it reserved", func(t *testing.T) {
		e := newTunnelEnv(t)
		p := e.pauseAt("reserved")
		got := make(chan reply, 1)
		go func() { got <- e.post(e.node.Credential, connectBody) }()
		p.wait(t)
		revoke(e)
		e.resume("reserved", p)
		if r := <-got; r.status != 404 {
			t.Fatalf("%d %s", r.status, r.body)
		}
		if !e.gone(e.node.NodeID) || e.lastSeen(e.node.NodeID) != nil || e.lastAddress(e.node.NodeID) != nil {
			t.Fatal("the removed node was admitted or recorded")
		}
	})
	t.Run("a connect paused after it authenticated and before it reserved", func(t *testing.T) {
		e := newTunnelEnv(t)
		p := e.pauseAt("authenticated")
		got := make(chan reply, 1)
		go func() { got <- e.post(e.node.Credential, connectBody) }()
		p.wait(t)
		revoke(e)
		e.resume("authenticated", p)
		if r := <-got; r.status != 404 || strings.Contains(r.body, "ticket") {
			t.Fatalf("%d %s", r.status, r.body)
		}
		if !e.gone(e.node.NodeID) || e.lastSeen(e.node.NodeID) != nil || e.lastAddress(e.node.NodeID) != nil {
			t.Fatal("a connect admitted before the removal left a reservation or a record")
		}
	})
	t.Run("a connect paused after its write and before its answer", func(t *testing.T) {
		e := newTunnelEnv(t)
		p := e.pauseAt("touched")
		got := make(chan reply, 1)
		go func() { got <- e.post(e.node.Credential, connectBody) }()
		p.wait(t)
		revoke(e)
		e.resume("touched", p)
		if r := <-got; r.status != 404 || strings.Contains(r.body, "ticket") {
			t.Fatalf("%d %s", r.status, r.body)
		}
		if !e.gone(e.node.NodeID) {
			t.Fatal("a connect admitted before the removal left a reservation")
		}
	})
	t.Run("a connect that replaces a dead tunnel and is paused", func(t *testing.T) {
		e := newTunnelEnv(t)
		var broken atomic.Bool
		old := e.upHealthy(1, e.node.NodeID, e.node.Credential, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if broken.Load() {
				http.Error(w, "no", 500)
				return
			}
			_, _ = io.WriteString(w, goodHealth)
		}))
		broken.Store(true)
		p := e.pauseAt("reserved")
		got := make(chan reply, 1)
		go func() { got <- e.post(e.node.Credential, connectBody) }()
		p.wait(t)
		revoke(e)
		e.resume("reserved", p)
		if r := <-got; r.status != 404 {
			t.Fatalf("%d %s", r.status, r.body)
		}
		eventually(t, "the old tunnel to close", old.closed)
		if !e.gone(e.node.NodeID) {
			t.Fatal("the replacement survived the removal")
		}
	})
	t.Run("an upgrade paused after its claim", func(t *testing.T) {
		e := newTunnelEnv(t)
		ticket := e.ticket(e.node.Credential)
		p := e.pauseAt("claimed")
		got := make(chan *websocket.Conn, 1)
		go func() { ws, _ := e.dial(e.node.Credential, ticket); got <- ws }()
		p.wait(t)
		revoke(e)
		e.resume("claimed", p)
		if ws := <-got; ws != nil {
			n := e.serveNode(ws, healthy())
			eventually(t, "the late upgrade to close", n.closed)
		}
		if !e.gone(e.node.NodeID) || e.s.Client(1, e.node.NodeID) != nil {
			t.Fatal("a late upgrade produced a usable tunnel")
		}
	})
	t.Run("a keepalive paused before its write", func(t *testing.T) {
		e := newTunnelEnv(t)
		e.upHealthy(1, e.node.NodeID, e.node.Credential, healthy())
		before := *e.lastSeen(e.node.NodeID)
		p := e.pauseAt("keepalive")
		e.advance(2 * time.Minute)
		p.wait(t)
		revoke(e)
		e.resume("keepalive", p)
		if err := e.s.Close(); err != nil {
			t.Fatal(err)
		}
		if !e.gone(e.node.NodeID) {
			t.Fatal("the tunnel outlived the removal")
		}
		if got := *e.lastSeen(e.node.NodeID); got != before {
			t.Fatalf("a keepalive after the removal wrote %d", got)
		}
		if err := e.s.touch(context.Background(), e.node.NodeID, 1, lossEpochs{}, ""); !errors.Is(err, ErrRefused) {
			t.Fatalf("a write for a removed node was not refused: %v", err)
		}
		if got := *e.lastSeen(e.node.NodeID); got != before {
			t.Fatalf("a write for a removed node changed last_seen_at to %d", got)
		}
	})
}

func TestServiceCloseWaitsForAdmittedWorkAndRefusesNewWork(t *testing.T) {
	e := newTunnelEnv(t)
	p := e.pauseAt("reserved")
	got := make(chan reply, 1)
	go func() { got <- e.post(e.node.Credential, connectBody) }()
	p.wait(t)
	closed := make(chan error, 1)
	go func() { closed <- e.s.Close() }()
	select {
	case err := <-closed:
		t.Fatalf("Close returned (%v) while a connect was still admitted", err)
	case <-time.After(150 * time.Millisecond):
	}
	e.resume("reserved", p)
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	<-got
	if !e.gone(e.node.NodeID) {
		t.Fatal("a reservation outlived Close")
	}
	if r := e.post(e.node.Credential, connectBody); r.status != 503 {
		t.Fatalf("after Close: %d", r.status)
	}
}

func TestADrainedServerEndsAHeldTunnel(t *testing.T) {
	tracker := drain.New()
	e := newTunnelEnv(t, envOptions{wrap: tracker.Handler})
	n := e.upHealthy(1, e.node.NodeID, e.node.Credential, healthy())
	tracker.Stop()
	if err := tracker.Wait(3 * time.Second); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the tunnel to end", func() bool { return e.gone(e.node.NodeID) && n.closed() })
}

func TestARepliesThatIsNotAHealthAnswerDropsTheTunnel(t *testing.T) {
	stall := func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"protocol":1,`)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}
	for name, handler := range map[string]http.HandlerFunc{
		"oversized": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, goodHealth+strings.Repeat(" ", 5000))
		},
		"long field": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"protocol":1,"version":"`+strings.Repeat("a", 101)+`","os":"linux","arch":"amd64","boot":"b1","clis":{},"allow_unprompted":false}`)
		},
		"failing status": func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500); _, _ = io.WriteString(w, goodHealth) },
		"other protocol": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"protocol":2,"version":"1","os":"linux","arch":"amd64","boot":"b1","clis":{},"allow_unprompted":false}`)
		},
		"wrong case": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"Protocol":1,"version":"1","os":"linux","arch":"amd64","boot":"b1","clis":{},"allow_unprompted":false}`)
		},
		"duplicate field": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"protocol":2,"protocol":1,"version":"1","os":"linux","arch":"amd64","boot":"b1","clis":{},"allow_unprompted":false}`)
		},
		"wrong type": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"protocol":1,"version":1,"os":"linux","arch":"amd64","boot":"b1","clis":{},"allow_unprompted":false}`)
		},
		"missing fields": func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `{"protocol":1}`) },
		"null field": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"protocol":1,"version":null,"os":"linux","arch":"amd64","boot":"b1","clis":{},"allow_unprompted":false}`)
		},
		"null protocol": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"protocol":null,"version":"1","os":"linux","arch":"amd64","boot":"b1","clis":{},"allow_unprompted":false}`)
		},
		"unknown field": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"protocol":1,"version":"1","os":"linux","arch":"amd64","boot":"b1","clis":{},"allow_unprompted":false,"path":"/home"}`)
		},
		"unknown key in place of a known one": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"protocol":1,"version":"1","os":"linux","arch":"amd64","boot":"b1","clis":{},"path":"/home"}`)
		},
		"missing boot": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"protocol":1,"version":"1","os":"linux","arch":"amd64","clis":{},"allow_unprompted":false}`)
		},
		"missing unprompted": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"protocol":1,"version":"1","os":"linux","arch":"amd64","boot":"b1","clis":{}}`)
		},
		"missing clis": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"protocol":1,"version":"1","os":"linux","arch":"amd64","boot":"b1","allow_unprompted":false}`)
		},
		"null clis": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"protocol":1,"version":"1","os":"linux","arch":"amd64","boot":"b1","clis":null,"allow_unprompted":false}`)
		},
		"array clis": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"protocol":1,"version":"1","os":"linux","arch":"amd64","boot":"b1","clis":[],"allow_unprompted":false}`)
		},
		"null cli entry": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"protocol":1,"version":"1","os":"linux","arch":"amd64","boot":"b1","clis":{"claude":null},"allow_unprompted":false}`)
		},
		"entry without found": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"protocol":1,"version":"1","os":"linux","arch":"amd64","boot":"b1","clis":{"claude":{"version":"1"}},"allow_unprompted":false}`)
		},
		"unknown field in an entry": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"protocol":1,"version":"1","os":"linux","arch":"amd64","boot":"b1","clis":{"claude":{"found":true,"path":"/x"}},"allow_unprompted":false}`)
		},
		"duplicate cli": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"protocol":1,"version":"1","os":"linux","arch":"amd64","boot":"b1","clis":{"claude":{"found":true},"claude":{"found":false}},"allow_unprompted":false}`)
		},
		"unknown cli": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"protocol":1,"version":"1","os":"linux","arch":"amd64","boot":"b1","clis":{"opencode":{"found":true}},"allow_unprompted":false}`)
		},
		"long cli version": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"protocol":1,"version":"1","os":"linux","arch":"amd64","boot":"b1","clis":{"claude":{"found":true,"version":"`+strings.Repeat("1", 65)+`"}},"allow_unprompted":false}`)
		},
		"bad boot": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"protocol":1,"version":"1","os":"linux","arch":"amd64","boot":"b 1","clis":{},"allow_unprompted":false}`)
		},
		"empty boot": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"protocol":1,"version":"1","os":"linux","arch":"amd64","boot":"","clis":{},"allow_unprompted":false}`)
		},
		"string unprompted": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"protocol":1,"version":"1","os":"linux","arch":"amd64","boot":"b1","clis":{},"allow_unprompted":"no"}`)
		},
		"trailing data": func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, goodHealth+`{}`) },
		"not json":      func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `healthy`) },
		"stalled body":  stall,
		"no answer":     func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
	} {
		t.Run(name, func(t *testing.T) {
			e := newTunnelEnv(t)
			n := e.up(e.node.Credential, handler)
			eventually(t, "the tunnel to be dropped", func() bool { return e.gone(e.node.NodeID) && n.closed() })
			if e.s.Client(1, e.node.NodeID) != nil {
				t.Fatal("an untrusted reply made a client")
			}
		})
	}
}

func TestAClosedTransportReleasesItsSlotEvenWhenTheCloseFrameCannotBeWritten(t *testing.T) {
	c, peer := tunnelPair(t)
	r := NewRegistry()
	entry, _, err := r.Reserve(1, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !entry.Join(c) {
		t.Fatal("join failed")
	}
	_ = peer.Close()
	if err := entry.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-c.Done():
	case <-time.After(time.Second):
		t.Fatal("the connection did not report that it ended")
	}
	if r.Current(1) != nil {
		t.Fatal("the slot was kept")
	}
	if _, _, err := r.Reserve(1, 1, nil); err != nil {
		t.Fatalf("the node cannot reconnect: %v", err)
	}
	_ = r.Close()
}

func requestsNeverEnd(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(context.WithoutCancel(r.Context())))
	})
}

func TestAConnectionThatEndsOnItsOwnIsSeenWithoutTheRequestEnding(t *testing.T) {
	e := newTunnelEnv(t, envOptions{wrap: requestsNeverEnd})
	n := e.upHealthy(1, e.node.NodeID, e.node.Credential, healthy())
	_ = n.conn.Close()
	eventually(t, "the registry to be empty", func() bool { return e.gone(e.node.NodeID) })
	if ticket := e.post(e.node.Credential, connectBody); ticket.status != 201 {
		t.Fatalf("%d %s", ticket.status, ticket.body)
	}
}

func (e *tunnelEnv) revoked(entry *Reservation) bool {
	entry.registry.mu.Lock()
	defer entry.registry.mu.Unlock()
	return entry.revoked
}

func TestAWorkerEndingItsOwnTunnelIsNotARevocation(t *testing.T) {
	e := newTunnelEnv(t, envOptions{wrap: requestsNeverEnd})
	n := e.upHealthy(1, e.node.NodeID, e.node.Credential, healthy())
	entry := e.s.reg.Current(e.node.NodeID)
	if entry == nil {
		t.Fatal("no tunnel")
	}
	_ = n.conn.Close()
	eventually(t, "the registry to be empty", func() bool { return e.gone(e.node.NodeID) })
	if e.revoked(entry) {
		t.Fatal("a tunnel that ended on its own was taken for a revocation")
	}
}

func TestAHeldUpgradeEndedByTheServerIsNotARevocation(t *testing.T) {
	tracker := drain.New()
	e := newTunnelEnv(t, envOptions{wrap: tracker.Handler, tweak: func(s *Service) { s.poll = time.Hour }})
	n := e.upHealthy(1, e.node.NodeID, e.node.Credential, healthy())
	entry := e.s.reg.Current(e.node.NodeID)
	if entry == nil {
		t.Fatal("no tunnel")
	}
	tracker.Stop()
	if err := tracker.Wait(3 * time.Second); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the tunnel to end", func() bool { return e.gone(e.node.NodeID) && n.closed() })
	if e.revoked(entry) {
		t.Fatal("a held upgrade ended by the server was taken for a revocation")
	}
}

type selfReleasingCloser struct{ entry *Reservation }

func (c *selfReleasingCloser) Close() error {
	go func() { _ = c.entry.Release() }()
	time.Sleep(50 * time.Millisecond)
	return nil
}

func TestAWorkerEndingItsOwnTunnelDoesNotRefuseTheReplacementBeingMade(t *testing.T) {
	r := NewRegistry()
	defer func() { _ = r.Close() }()
	old, _, err := r.Reserve(1, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !old.Join(&selfReleasingCloser{entry: old}) {
		t.Fatal("join failed")
	}
	if _, _, err := r.Reserve(1, 1, old); err != nil {
		t.Fatalf("the replacement was refused: %v", err)
	}
	if r.Current(1) == nil || r.Current(1) == old {
		t.Fatal("the replacement was not installed")
	}
}
