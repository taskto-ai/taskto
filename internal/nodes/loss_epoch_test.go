package nodes

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func (f *fixture) userEpoch(user int64) (epoch int64) {
	f.t.Helper()
	if err := f.raw.QueryRow(`SELECT node_loss_epoch FROM users WHERE id=?`, user).Scan(&epoch); err != nil {
		f.t.Fatal(err)
	}
	return epoch
}

func (f *fixture) nodeEpoch(node int64) (epoch int64) {
	f.t.Helper()
	if err := f.raw.QueryRow(`SELECT loss_epoch FROM nodes WHERE id=?`, node).Scan(&epoch); err != nil {
		f.t.Fatal(err)
	}
	return epoch
}

func (e *tunnelEnv) loseUser(user int64, hook bool) {
	e.t.Helper()
	mustExec(e.t, e.s.db, `UPDATE users SET disabled_at='2026-01-01T00:00:00Z', node_loss_epoch=node_loss_epoch+1 WHERE id=?`, user)
	if hook {
		e.s.EndUser(user)
	}
}

func (e *tunnelEnv) regainUser(user int64) {
	e.t.Helper()
	mustExec(e.t, e.s.db, `UPDATE users SET disabled_at=NULL WHERE id=?`, user)
}

func (e *tunnelEnv) loseGrants(node int64, hook bool) {
	e.t.Helper()
	mustExec(e.t, e.s.db, `DELETE FROM node_workspaces WHERE node_id=?`, node)
	mustExec(e.t, e.s.db, `UPDATE nodes SET loss_epoch=loss_epoch+1 WHERE id=?`, node)
	if hook {
		e.s.EndNodes([]int64{node})
	}
}

func (e *tunnelEnv) regrant(node, user, workspace int64) {
	e.t.Helper()
	mustExec(e.t, e.s.db, `INSERT INTO node_workspaces(node_id,workspace_id,user_id) VALUES(?,?,?)`, node, workspace, user)
}

func (e *tunnelEnv) postAsync(credential string) chan reply {
	got := make(chan reply, 1)
	go func() { got <- e.post(credential, connectBody) }()
	return got
}

type lossKind struct {
	name   string
	lose   func(e *tunnelEnv, hook bool)
	regain func(e *tunnelEnv)
	hook   func(e *tunnelEnv)
}

func lossKinds() []lossKind {
	return []lossKind{
		{"the account was disabled and enabled again",
			func(e *tunnelEnv, hook bool) { e.loseUser(1, hook) },
			func(e *tunnelEnv) { e.regainUser(1) },
			func(e *tunnelEnv) { e.s.EndUser(1) }},
		{"the last workspace was dropped and granted again",
			func(e *tunnelEnv, hook bool) { e.loseGrants(e.node.NodeID, hook) },
			func(e *tunnelEnv) { e.regrant(e.node.NodeID, 1, 1) },
			func(e *tunnelEnv) { e.s.EndNodes([]int64{e.node.NodeID}) }},
	}
}

func containsTicket(body string) bool {
	return strings.HasPrefix(body, `{"ticket":`)
}

func ticketOf(t *testing.T, body string) string {
	t.Helper()
	var reply TunnelTicket
	if err := json.Unmarshal([]byte(body), &reply); err != nil || reply.Ticket == "" {
		t.Fatalf("no ticket in %q: %v", body, err)
	}
	return reply.Ticket
}

func TestAConnectThatReadTheLossCountsBeforeALossIsNotAdmittedAfterItEvenWhenTheAccessCameBack(t *testing.T) {
	for _, kind := range lossKinds() {
		for _, hook := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, hook run before it resumed: %v", kind.name, hook), func(t *testing.T) {
				e := newTunnelEnv(t)
				p := e.pauseAt("authenticated")
				got := e.postAsync(e.node.Credential)
				p.wait(t)
				kind.lose(e, hook)
				kind.regain(e)
				e.resume("authenticated", p)
				if r := <-got; r.status != 404 || containsTicket(r.body) {
					t.Fatalf("%d %s", r.status, r.body)
				}
				if !e.gone(e.node.NodeID) || e.lastSeen(e.node.NodeID) != nil || e.lastAddress(e.node.NodeID) != nil {
					t.Fatal("a connect that started before the loss was admitted or recorded")
				}
				if !hook {
					kind.hook(e)
				}
				if r := e.post(e.node.Credential, connectBody); r.status != 201 {
					t.Fatalf("a connect that started after the loss: %d %s", r.status, r.body)
				}
			})
		}
	}
}

func TestALateHookNeitherClosesNorRefusesWhatStartedAfterTheLoss(t *testing.T) {
	for _, kind := range lossKinds() {
		t.Run(kind.name+", a tunnel published before the hook ran", func(t *testing.T) {
			e := newTunnelEnv(t, envOptions{tweak: func(s *Service) { s.poll = time.Hour }})
			kind.lose(e, false)
			kind.regain(e)
			n := e.upHealthy(1, e.node.NodeID, e.node.Credential, healthy())
			kind.hook(e)
			if n.closed() || e.s.Client(1, e.node.NodeID) == nil {
				t.Fatal("the late hook of a loss closed a tunnel that started after it")
			}
		})
		t.Run(kind.name+", a connect paused while the hook ran", func(t *testing.T) {
			e := newTunnelEnv(t)
			kind.lose(e, false)
			kind.regain(e)
			p := e.pauseAt("authenticated")
			got := e.postAsync(e.node.Credential)
			p.wait(t)
			kind.hook(e)
			e.resume("authenticated", p)
			if r := <-got; r.status != 201 {
				t.Fatalf("the late hook of a loss refused a connect that started after it: %d %s", r.status, r.body)
			}
		})
	}
}

func TestALossOfAnotherPersonOrAnotherComputerLeavesAPausedConnectAlone(t *testing.T) {
	e := newTunnelEnv(t)
	other := e.secondNode()
	p := e.pauseAt("authenticated")
	got := e.postAsync(e.node.Credential)
	p.wait(t)
	e.loseUser(2, true)
	e.loseGrants(other.NodeID, true)
	e.resume("authenticated", p)
	if r := <-got; r.status != 201 {
		t.Fatalf("%d %s", r.status, r.body)
	}
}

func TestALossOfAnotherPersonOrComputerLeavesAPublishedTunnelAlone(t *testing.T) {
	e := newTunnelEnv(t)
	other := e.secondNode()
	n := e.upHealthy(1, e.node.NodeID, e.node.Credential, healthy())
	e.loseUser(2, true)
	e.loseGrants(other.NodeID, true)
	time.Sleep(100 * time.Millisecond)
	if n.closed() || e.s.Client(1, e.node.NodeID) == nil {
		t.Fatal("a loss of someone else ended a tunnel")
	}
}

func TestAStaleConnectNeverEvictsTheTunnelItWouldReplace(t *testing.T) {
	e := newTunnelEnv(t, envOptions{tweak: func(s *Service) { s.poll = time.Hour; s.health = time.Minute }})
	var broken atomic.Bool
	old := e.upHealthy(1, e.node.NodeID, e.node.Credential, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if broken.Load() {
			http.Error(w, "no", 500)
			return
		}
		_, _ = io.WriteString(w, goodHealth)
	}))
	broken.Store(true)
	p := e.pauseAt("authenticated")
	got := e.postAsync(e.node.Credential)
	p.wait(t)
	mustExec(t, e.s.db, `UPDATE nodes SET loss_epoch=loss_epoch+1 WHERE id=?`, e.node.NodeID)
	e.resume("authenticated", p)
	if r := <-got; r.status != 404 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if old.closed() || e.gone(e.node.NodeID) {
		t.Fatal("a connect that was already stale ended the tunnel it would have replaced")
	}
}

func TestAConnectThatReadTheLossCountsBeforeALossIsToldNotFoundBeforeItIsToldTheComputerIsBusy(t *testing.T) {
	e := newTunnelEnv(t, envOptions{tweak: func(s *Service) { s.poll = time.Hour; s.health = time.Minute }})
	live := e.upHealthy(1, e.node.NodeID, e.node.Credential, healthy())
	p := e.pauseAt("authenticated")
	got := e.postAsync(e.node.Credential)
	p.wait(t)
	mustExec(t, e.s.db, `UPDATE nodes SET loss_epoch=loss_epoch+1 WHERE id=?`, e.node.NodeID)
	e.resume("authenticated", p)
	if r := <-got; r.status != 404 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if live.closed() {
		t.Fatal("a stale connect ended the tunnel that answers")
	}
}

func TestATicketReservedBeforeALossIsNotJoinedAfterItWhenTheAccessCameBack(t *testing.T) {
	for _, kind := range lossKinds() {
		t.Run(kind.name, func(t *testing.T) {
			e := newTunnelEnv(t, envOptions{tweak: func(s *Service) { s.poll = time.Hour; s.health = time.Minute }})
			ticket := e.ticket(e.node.Credential)
			claimed := e.pauseAt("claimed")
			got := make(chan error, 1)
			go func() {
				ws, err := e.dial(e.node.Credential, ticket)
				if ws != nil {
					t.Cleanup(func() { _ = ws.Close() })
				}
				got <- err
			}()
			claimed.wait(t)
			kind.lose(e, false)
			kind.regain(e)
			joined := e.pauseAt("joined")
			e.resume("claimed", claimed)
			eventually(t, "the stale ticket to be given up", func() bool { return e.gone(e.node.NodeID) })
			select {
			case <-joined.hit:
				t.Fatal("a ticket reserved before the loss was joined")
			default:
			}
			if e.s.Client(1, e.node.NodeID) != nil {
				t.Fatal("a stale ticket produced a tunnel")
			}
			if err := <-got; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestAHealthAnswerThatArrivesAfterALossIsNotPublished(t *testing.T) {
	for _, kind := range lossKinds() {
		t.Run(kind.name, func(t *testing.T) {
			e := newTunnelEnv(t, envOptions{tweak: func(s *Service) { s.poll = time.Hour }})
			p := e.pauseAt("publishing")
			n := e.up(e.node.Credential, healthy())
			p.wait(t)
			kind.lose(e, false)
			kind.regain(e)
			e.resume("publishing", p)
			eventually(t, "the stale tunnel to close", n.closed)
			if e.s.Client(1, e.node.NodeID) != nil {
				t.Fatal("a tunnel whose connection started before the loss was published")
			}
			if online, _ := e.s.reg.HomeRoute(1, e.node.NodeID); online {
				t.Fatal("the stale tunnel is online")
			}
		})
	}
}

func TestAPublishedTunnelThatLostAndRegainedAccessEndsAtTheNextPollWhateverTheHooksDid(t *testing.T) {
	for _, kind := range lossKinds() {
		t.Run(kind.name, func(t *testing.T) {
			e := newTunnelEnv(t)
			n := e.upHealthy(1, e.node.NodeID, e.node.Credential, healthy())
			kind.lose(e, false)
			kind.regain(e)
			eventually(t, "the tunnel to end", func() bool { return e.gone(e.node.NodeID) })
			eventually(t, "the node's side to close", n.closed)
		})
	}
}

func TestAConnectThatLostItsAccessAfterItReservedNeitherWritesNorAnswers(t *testing.T) {
	for _, kind := range lossKinds() {
		t.Run(kind.name, func(t *testing.T) {
			e := newTunnelEnv(t)
			p := e.pauseAt("reserved")
			got := e.postAsync(e.node.Credential)
			p.wait(t)
			kind.lose(e, false)
			kind.regain(e)
			e.resume("reserved", p)
			if r := <-got; r.status != 404 || containsTicket(r.body) {
				t.Fatalf("%d %s", r.status, r.body)
			}
			if e.lastSeen(e.node.NodeID) != nil || e.lastAddress(e.node.NodeID) != nil {
				t.Fatal("a connect that lost its access wrote the connection's metadata")
			}
			if !e.gone(e.node.NodeID) {
				t.Fatal("a refused connect left a reservation")
			}
		})
	}
}

func TestAConnectAnsweredBeforeALossGivesATicketThatCannotJoinAfterIt(t *testing.T) {
	for _, kind := range lossKinds() {
		t.Run(kind.name, func(t *testing.T) {
			e := newTunnelEnv(t, envOptions{tweak: func(s *Service) { s.poll = time.Hour }})
			p := e.pauseAt("touched")
			got := e.postAsync(e.node.Credential)
			p.wait(t)
			kind.lose(e, false)
			kind.regain(e)
			e.resume("touched", p)
			r := <-got
			if r.status != 201 {
				t.Fatalf("%d %s", r.status, r.body)
			}
			joined := e.pauseAt("joined")
			ws, err := e.dial(e.node.Credential, ticketOf(t, r.body))
			if ws != nil {
				t.Cleanup(func() { _ = ws.Close() })
			}
			_ = err
			eventually(t, "the ticket to be given up", func() bool { return e.gone(e.node.NodeID) })
			select {
			case <-joined.hit:
				t.Fatal("a ticket from before the loss was joined")
			default:
			}
		})
	}
}

func TestAConnectAnsweredAfterTheLossHookHasRunIsRefused(t *testing.T) {
	for _, kind := range lossKinds() {
		t.Run(kind.name, func(t *testing.T) {
			e := newTunnelEnv(t)
			p := e.pauseAt("touched")
			got := e.postAsync(e.node.Credential)
			p.wait(t)
			kind.lose(e, true)
			e.resume("touched", p)
			if r := <-got; r.status != 404 || containsTicket(r.body) {
				t.Fatalf("%d %s", r.status, r.body)
			}
		})
	}
}

func TestALossIsSeenAtOnceByEveryReaderOfTheTunnelAndCachedClients(t *testing.T) {
	e := newTunnelEnv(t, envOptions{tweak: func(s *Service) { s.poll = time.Hour; s.health = time.Minute }})
	var asked atomic.Int64
	n := e.upHealthy(1, e.node.NodeID, e.node.Credential, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			asked.Add(1)
		}
		healthy().ServeHTTP(w, r)
	}))
	cached := e.s.Client(1, e.node.NodeID)
	before := asked.Load()
	entries := e.s.reg.loseWhere(func(r *Reservation) bool { return r.user == 1 })
	if len(entries) != 1 {
		t.Fatalf("lost entries %d", len(entries))
	}
	if e.s.Client(1, e.node.NodeID) != nil {
		t.Fatal("a lost tunnel still has a client")
	}
	if online, _ := e.s.reg.HomeRoute(1, e.node.NodeID); online {
		t.Fatal("a lost tunnel is online")
	}
	if entries[0].Open() {
		t.Fatal("a lost tunnel is still open to a stream")
	}
	req, err := http.NewRequest(http.MethodGet, "http://node/health", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := cached.RoundTrip(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if err == nil || asked.Load() != before {
		t.Fatalf("a client taken before the loss dispatched: %v, %d requests", err, asked.Load()-before)
	}
	if n.closed() {
		t.Fatal("marking the loss closed the socket by itself")
	}
	closeAll(entries)
	eventually(t, "the lost tunnel to close", n.closed)
}

func TestALossOfSeveralComputersIsSeenAtOnceBeforeAnyOfThemIsClosed(t *testing.T) {
	e := newTunnelEnv(t)
	other := e.secondNode()
	e.upHealthy(1, e.node.NodeID, e.node.Credential, healthy())
	e.upHealthy(2, other.NodeID, other.Credential, healthy())
	entries := e.s.reg.loseWhere(func(*Reservation) bool { return true })
	if len(entries) != 2 || e.s.Client(1, e.node.NodeID) != nil || e.s.Client(2, other.NodeID) != nil {
		t.Fatalf("%d entries lost, and a computer waiting to be closed is still usable", len(entries))
	}
	closeAll(entries)
}

func TestAnAccountLossMarksThePublishedTunnelOfflineBeforeTheHomeCleanupWaits(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	e.grant(1, node)
	stuck := e.holdStream(1, nil)
	mustExec(t, e.d, `UPDATE users SET node_loss_epoch=node_loss_epoch+1 WHERE id=1`)
	m := e.s.home
	m.mu.Lock()
	epoch := m.epoch
	m.mu.Unlock()
	done := make(chan struct{})
	go func() { e.s.EndUser(1); close(done) }()
	eventually(t, "the home cleanup to start waiting", func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.epoch > epoch
	})
	if e.s.Client(1, node) != nil {
		t.Error("the tunnel served while the cleanup waited")
	}
	if online, _ := e.s.reg.HomeRoute(1, node); online {
		t.Error("the tunnel was online while the cleanup waited")
	}
	m.leave(stuck)
	<-done
}

func TestTheRemovalOfAComputerMarksItsTunnelOfflineBeforeTheHomeCleanupWaits(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	e.grant(1, node)
	stuck := e.holdStream(1, nil)
	m := e.s.home
	m.mu.Lock()
	epoch := m.epoch
	m.mu.Unlock()
	done := make(chan error, 1)
	go func() { done <- e.s.Revoke(t.Context(), 1, node) }()
	eventually(t, "the home cleanup to start waiting", func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.epoch > epoch
	})
	if e.s.Client(1, node) != nil {
		t.Error("the tunnel served while the cleanup waited")
	}
	if online, _ := e.s.reg.HomeRoute(1, node); online {
		t.Error("the tunnel was online while the cleanup waited")
	}
	m.leave(stuck)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestAnAccountThatIsGoneEndsEveryTunnelItHad(t *testing.T) {
	e := newTunnelEnv(t)
	if _, _, err := e.s.reg.ReserveFor(77, 99, "", nil); err != nil {
		t.Fatal(err)
	}
	e.s.EndUser(99)
	if !e.gone(77) {
		t.Fatal("a reservation of an account with no row stayed")
	}
}

func TestAConnectStalledInItsBodyEndsAtTheBodyDeadline(t *testing.T) {
	e := newTunnelEnv(t, envOptions{tweak: func(s *Service) { s.bodyWait = time.Second }})
	conn, err := net.Dial("tcp", e.srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := fmt.Fprintf(conn, "POST /node/connect HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\nContent-Type: application/json\r\nContent-Length: 40\r\nExpect: 100-continue\r\n\r\n", e.node.Credential); err != nil {
		t.Fatal(err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	if status, err := reader.ReadString('\n'); err != nil || !strings.HasPrefix(status, "HTTP/1.1 100 ") {
		t.Fatalf("the handler never started reading the body: %q, %v", status, err)
	}
	if _, err := fmt.Fprint(conn, "{\"protocol\":"); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := io.ReadAll(reader); err != nil && !errors.Is(err, io.EOF) && !strings.Contains(err.Error(), "reset") {
		t.Fatal(err)
	}
	if time.Since(start) > 5*time.Second || !e.gone(e.node.NodeID) {
		t.Fatalf("the stalled connect was still open after %v", time.Since(start))
	}
}

func TestTheLossesOfTheLoginAndOfTheComputerCountOnceInTheirTransactions(t *testing.T) {
	t.Run("the person drops the last workspace, not one of two, and nothing twice", func(t *testing.T) {
		e := newTunnelEnv(t)
		if w := e.put(1, e.node.NodeID, `{"workspaces":[3]}`); w.Code != 204 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		if e.nodeEpoch(e.node.NodeID) != 0 {
			t.Fatal("dropping one of two workspaces is not a loss of the computer")
		}
		if w := e.put(1, e.node.NodeID, `{"workspaces":[]}`); w.Code != 204 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		if e.nodeEpoch(e.node.NodeID) != 1 {
			t.Fatal("dropping the last workspace is a loss of the computer")
		}
		if w := e.put(1, e.node.NodeID, `{"workspaces":[]}`); w.Code != 204 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		if e.nodeEpoch(e.node.NodeID) != 1 || e.userEpoch(1) != 0 {
			t.Fatal("an empty set on a computer that had nothing counted a loss")
		}
	})
	t.Run("a refused change counts nothing", func(t *testing.T) {
		e := newTunnelEnv(t)
		if w := e.put(1, e.node.NodeID, `{"workspaces":[1,1]}`); w.Code == 204 {
			t.Fatalf("%d", w.Code)
		}
		if e.nodeEpoch(e.node.NodeID) != 0 {
			t.Fatal("a refused change counted a loss")
		}
	})
	t.Run("a change that rolls back counts nothing", func(t *testing.T) {
		e := newTunnelEnv(t)
		mustExec(t, e.raw, `CREATE TRIGGER refuse_loss AFTER UPDATE OF loss_epoch ON nodes BEGIN SELECT RAISE(ABORT, 'refused'); END`)
		if w := e.put(1, e.node.NodeID, `{"workspaces":[]}`); w.Code == 204 {
			t.Fatalf("%d", w.Code)
		}
		if e.nodeEpoch(e.node.NodeID) != 0 || len(grants(t, e.raw, e.node.NodeID)) != 2 {
			t.Fatal("a rolled-back change left a count or a missing grant")
		}
	})
	t.Run("the removal of a computer ends it and counts for no one else", func(t *testing.T) {
		e := newTunnelEnv(t)
		other := e.secondNode()
		n := e.upHealthy(1, e.node.NodeID, e.node.Credential, healthy())
		if err := e.s.Revoke(t.Context(), 2, e.node.NodeID); err == nil {
			t.Fatal("another person removed the computer")
		}
		if n.closed() {
			t.Fatal("a refused removal ended the tunnel")
		}
		if err := e.s.Revoke(t.Context(), 1, e.node.NodeID); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the tunnel to end", n.closed)
		if e.nodeEpoch(other.NodeID) != 0 {
			t.Fatal("the removal counted a loss of another computer")
		}
	})
}

func TestTheAccountsTransactionsCountTheLossOfThePersonAndOfTheComputersLeftWithNothing(t *testing.T) {
	f := newFixture(t)
	f.admin(1, 1)
	f.admin(2, 1)
	f.admin(2, 3)
	first := f.granted(1, 3)
	second := f.granted(1)
	var closed [][]int64
	f.accounts.OnNodesEnded(func(nodes []int64) { closed = append(closed, nodes) })
	if w := f.request("DELETE", "/api/workspaces/1/members/1", "", 2, "192.0.2.3:1"); w.Code != 204 && w.Code != 200 {
		t.Fatalf("removal: %d %s", w.Code, w.Body)
	}
	if f.nodeEpoch(second.NodeID) != 1 || f.nodeEpoch(first.NodeID) != 0 || f.userEpoch(1) != 0 {
		t.Fatalf("epochs: left with nothing %d, with another workspace %d, person %d", f.nodeEpoch(second.NodeID), f.nodeEpoch(first.NodeID), f.userEpoch(1))
	}
	if len(closed) != 1 || len(closed[0]) != 1 || closed[0][0] != second.NodeID {
		t.Fatalf("the computers told to end after the commit: %v", closed)
	}
	if w := f.request("DELETE", "/api/workspaces/1/members/1", "", 2, "192.0.2.3:1"); w.Code == 204 || w.Code == 200 || f.nodeEpoch(second.NodeID) != 1 {
		t.Fatalf("a removal of someone who is not a member: %d", w.Code)
	}
}

func TestAMemberRemovalThatRollsBackCountsNothing(t *testing.T) {
	f := newFixture(t)
	f.admin(1, 1)
	f.admin(2, 1)
	second := f.granted(1)
	mustExec(t, f.raw, `CREATE TRIGGER refuse_audit BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	if w := f.request("DELETE", "/api/workspaces/1/members/1", "", 2, "192.0.2.3:1"); w.Code == 204 || w.Code == 200 {
		t.Fatalf("removal: %d", w.Code)
	}
	if f.nodeEpoch(second.NodeID) != 0 || len(grants(t, f.raw, second.NodeID)) != 1 {
		t.Fatal("a removal that rolled back counted a loss or removed a grant")
	}
}

func TestAnAccountThatIsDisabledOnceIsALossOfThePersonOnce(t *testing.T) {
	f := newFixture(t)
	mustExec(t, f.raw, `INSERT OR IGNORE INTO memberships(workspace_id,user_id,role) VALUES(1,2,'admin'),(2,2,'admin'),(3,2,'admin')`)
	mustExec(t, f.raw, `UPDATE memberships SET role='admin' WHERE user_id=2`)
	f.granted(1, 3)
	if w := f.request("POST", "/api/workspaces/1/members/1/disable", "", 1, owner); w.Code == 204 || w.Code == 200 || f.userEpoch(1) != 0 {
		t.Fatalf("a member disabled themselves: %d", w.Code)
	}
	if w := f.request("POST", "/api/workspaces/1/members/1/disable", "", 2, "192.0.2.3:1"); w.Code != 204 && w.Code != 200 {
		t.Fatalf("disable: %d %s", w.Code, w.Body)
	}
	if w := f.request("POST", "/api/workspaces/1/members/1/disable", "", 2, "192.0.2.3:1"); w.Code != 204 && w.Code != 200 {
		t.Fatalf("disable again: %d %s", w.Code, w.Body)
	}
	if f.userEpoch(1) != 1 || f.userEpoch(2) != 0 {
		t.Fatalf("the person's loss counted %d, another person's %d", f.userEpoch(1), f.userEpoch(2))
	}
}

func TestADisablingThatRollsBackCountsNothing(t *testing.T) {
	f := newFixture(t)
	mustExec(t, f.raw, `INSERT OR IGNORE INTO memberships(workspace_id,user_id,role) VALUES(1,2,'admin'),(2,2,'admin'),(3,2,'admin')`)
	mustExec(t, f.raw, `UPDATE memberships SET role='admin' WHERE user_id=2`)
	mustExec(t, f.raw, `CREATE TRIGGER refuse_audit BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	if w := f.request("POST", "/api/workspaces/1/members/1/disable", "", 2, "192.0.2.3:1"); w.Code == 204 || w.Code == 200 {
		t.Fatalf("disable: %d", w.Code)
	}
	var disabled bool
	if err := f.raw.QueryRow(`SELECT disabled_at IS NOT NULL FROM users WHERE id=1`).Scan(&disabled); err != nil {
		t.Fatal(err)
	}
	if f.userEpoch(1) != 0 || disabled {
		t.Fatalf("a disabling that rolled back counted a loss (%d) or disabled the person (%v)", f.userEpoch(1), disabled)
	}
}

func TestTheAdminsSwitchCountsTheComputersLeftWithNothing(t *testing.T) {
	f := newFixture(t)
	f.admin(1, 1)
	first := f.granted(1, 3)
	second := f.granted(1)
	if got := f.setSwitch(1, 1, "off"); got != 200 {
		t.Fatalf("PATCH = %d", got)
	}
	if f.nodeEpoch(second.NodeID) != 1 || f.nodeEpoch(first.NodeID) != 0 {
		t.Fatal("the switch must count the computer left with nothing and not the one with another workspace")
	}
	if got := f.setSwitch(1, 1, "allowed"); got != 200 {
		t.Fatalf("PATCH = %d", got)
	}
	if f.nodeEpoch(second.NodeID) != 1 {
		t.Fatal("turning the switch on is not a loss")
	}
}

func TestAnAccountThatAsksToBeDeletedIsALossOfThePerson(t *testing.T) {
	f := newFixture(t)
	f.granted(1, 3)
	if w := f.request("POST", "/api/me/deletion", `{"password":"wrong"}`, 1, owner); w.Code == 202 || f.userEpoch(1) != 0 {
		t.Fatalf("a refused request: %d, epoch %d", w.Code, f.userEpoch(1))
	}
	if w := f.request("POST", "/api/me/deletion", fmt.Sprintf(`{"password":%q}`, testPassword), 1, owner); w.Code != 202 {
		t.Fatalf("deletion: %d %s", w.Code, w.Body)
	}
	if f.userEpoch(1) != 1 {
		t.Fatalf("the loss counted %d", f.userEpoch(1))
	}
}

type heldCloser struct {
	entered chan struct{}
	release chan struct{}
}

func (c *heldCloser) Close() error {
	c.entered <- struct{}{}
	<-c.release
	return nil
}

func TestAReservationBehindTheOccupantIsRefusedAndOneAheadReplacesAStaleOccupant(t *testing.T) {
	t.Run("behind", func(t *testing.T) {
		r := NewRegistry()
		fresh, _, err := r.reserveAt(1, 1, "", lossEpochs{node: 1}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := r.reserveAt(1, 1, "", lossEpochs{}, fresh); !errors.Is(err, ErrRefused) {
			t.Fatalf("a reservation behind the one it would replace: %v", err)
		}
		if _, _, err := r.reserveAt(1, 1, "", lossEpochs{}, nil); !errors.Is(err, ErrRefused) {
			t.Fatalf("a reservation behind the occupant of an empty-handed request: %v", err)
		}
		if r.Current(1) != fresh {
			t.Fatal("a reservation that was behind removed the occupant")
		}
	})
	t.Run("ahead", func(t *testing.T) {
		r := NewRegistry()
		stale, _, err := r.reserveAt(1, 1, "", lossEpochs{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		fresh, _, err := r.reserveAt(1, 1, "", lossEpochs{user: 1}, nil)
		if err != nil || r.Current(1) != fresh {
			t.Fatalf("a reservation ahead of a stale occupant was not installed: %v", err)
		}
		select {
		case <-stale.done:
		default:
			t.Fatal("the stale occupant was not ended")
		}
	})
	t.Run("equal", func(t *testing.T) {
		r := NewRegistry()
		if _, _, err := r.reserveAt(1, 1, "", lossEpochs{}, nil); err != nil {
			t.Fatal(err)
		}
		if _, _, err := r.reserveAt(1, 1, "", lossEpochs{}, nil); !errors.Is(err, ErrTunnelBusy) {
			t.Fatalf("an equal reservation with no replacement named: %v", err)
		}
	})
}

func TestALateHookNeverRefusesAReplacementThatIsAheadOfTheEntryItCloses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		ahead  lossEpochs
		wantOK bool
	}{
		{"a replacement that started after the loss", lossEpochs{node: 1}, true},
		{"a replacement of the same count", lossEpochs{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := NewRegistry()
			old, _, err := r.reserveAt(1, 1, "", lossEpochs{}, nil)
			if err != nil {
				t.Fatal(err)
			}
			closer := &heldCloser{entered: make(chan struct{}, 1), release: make(chan struct{})}
			if !old.Join(closer) {
				t.Fatal("join")
			}
			done := make(chan error, 1)
			go func() {
				_, _, err := r.reserveAt(1, 1, "", tc.ahead, old)
				done <- err
			}()
			<-closer.entered
			hooked := make(chan struct{})
			go func() { _ = old.Close(); close(hooked) }()
			eventually(t, "the hook's close to be recorded", func() bool {
				r.mu.Lock()
				defer r.mu.Unlock()
				return old.revoked
			})
			close(closer.release)
			err = <-done
			<-hooked
			if tc.wantOK && (err != nil || r.Current(1) == nil || r.Current(1) == old) {
				t.Fatalf("the late hook refused a replacement that is ahead of the entry it closed: %v", err)
			}
			if !tc.wantOK && !errors.Is(err, ErrRefused) {
				t.Fatalf("a close of the same generation did not refuse the replacement: %v", err)
			}
		})
	}
}

func TestAConnectThatPassedItsCheckNeverReplacesOrOutlastsAFreshTunnel(t *testing.T) {
	for _, brokenFresh := range []bool{false, true} {
		t.Run(fmt.Sprintf("the fresh tunnel is unhealthy: %v", brokenFresh), func(t *testing.T) {
			e := newTunnelEnv(t, envOptions{tweak: func(s *Service) { s.poll = time.Hour }})
			var broken atomic.Bool
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if broken.Load() {
					http.Error(w, "no", 500)
					return
				}
				healthy().ServeHTTP(w, r)
			})
			old := e.upHealthy(1, e.node.NodeID, e.node.Credential, healthy())
			p := e.pauseAt("checked")
			got := e.postAsync(e.node.Credential)
			p.wait(t)
			e.pauses.Delete("checked")
			e.loseGrants(e.node.NodeID, true)
			eventually(t, "the old tunnel to end", old.closed)
			e.regrant(e.node.NodeID, 1, 1)
			fresh := e.upHealthy(1, e.node.NodeID, e.node.Credential, handler)
			entry := e.s.reg.Current(e.node.NodeID)
			broken.Store(brokenFresh)
			p.open()
			if r := <-got; r.status != 404 {
				t.Fatalf("a connect that was stale got %d %s", r.status, r.body)
			}
			if fresh.closed() || e.s.reg.Current(e.node.NodeID) != entry {
				t.Fatal("a connect that was stale replaced or ended a tunnel that started after the loss")
			}
		})
	}
}

func TestAConnectThatReadTheLossCountsBeforeALossNeverReachesTheRegistry(t *testing.T) {
	for _, kind := range lossKinds() {
		t.Run(kind.name, func(t *testing.T) {
			e := newTunnelEnv(t)
			authenticated := e.pauseAt("authenticated")
			got := e.postAsync(e.node.Credential)
			authenticated.wait(t)
			kind.lose(e, false)
			kind.regain(e)
			reached := e.pauseAt("reserved")
			e.resume("authenticated", authenticated)
			select {
			case r := <-got:
				if r.status != 404 {
					t.Fatalf("%d %s", r.status, r.body)
				}
			case <-reached.hit:
				t.Fatal("a connect that read the counts before the loss was installed in the registry")
			case <-time.After(5 * time.Second):
				t.Fatal("the connect never answered")
			}
		})
	}
}

func TestACountThatCannotBeReadIsNotEvidenceOfAccess(t *testing.T) {
	e := newTunnelEnv(t)
	if !e.s.holds(t.Context(), e.node.NodeID, 1, lossEpochs{}) {
		t.Fatal("the counts of a live computer were refused")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if e.s.holds(ctx, e.node.NodeID, 1, lossEpochs{}) {
		t.Fatal("a read that failed was taken as proof that access was kept")
	}
}

func TestALossHookThatCannotReadTheCountTreatsItAsALoss(t *testing.T) {
	e := newTunnelEnv(t)
	e.upHealthy(1, e.node.NodeID, e.node.Credential, healthy())
	if err := e.s.db.Close(); err != nil {
		t.Fatal(err)
	}
	e.s.EndNodes([]int64{e.node.NodeID})
	if !e.gone(e.node.NodeID) {
		t.Fatal("a hook that could not read the count kept the tunnel it would have ended")
	}
}

func TestTheRemovalOfAComputerCountsAsALossOfThatComputerOnly(t *testing.T) {
	e := newTunnelEnv(t)
	other := e.secondNode()
	if err := e.s.Revoke(t.Context(), 1, e.node.NodeID); err != nil {
		t.Fatal(err)
	}
	if e.nodeEpoch(e.node.NodeID) != 1 || e.nodeEpoch(other.NodeID) != 0 || e.userEpoch(1) != 0 {
		t.Fatalf("epochs after a removal: computer %d, another computer %d, person %d", e.nodeEpoch(e.node.NodeID), e.nodeEpoch(other.NodeID), e.userEpoch(1))
	}
}

func TestAConnectThatStartedAfterALossReplacesTheStaleTunnelWithoutAskingIfItAnswers(t *testing.T) {
	for _, kind := range lossKinds() {
		t.Run(kind.name, func(t *testing.T) {
			e := newTunnelEnv(t, envOptions{tweak: func(s *Service) { s.poll = time.Hour }})
			old := e.upHealthy(1, e.node.NodeID, e.node.Credential, healthy())
			kind.lose(e, false)
			kind.regain(e)
			if r := e.post(e.node.Credential, connectBody); r.status != 201 {
				t.Fatalf("a connect that started after the loss was told %d %s while the older tunnel still answered", r.status, r.body)
			}
			eventually(t, "the older tunnel to end", old.closed)
		})
	}
}
