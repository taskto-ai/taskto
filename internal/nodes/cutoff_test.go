package nodes

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func (r *Registry) openStamps() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.open)
}

func (r *Registry) cutoffs() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.cutUser) + len(r.cutNode)
}

func (r *Registry) isStale(st *Stamp, node, user int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.staleLocked(st, node, user)
}

func (e *tunnelEnv) loseUser(user int64) {
	e.t.Helper()
	e.s.reg.NoteLoss(user)
	mustExec(e.t, e.s.db, `UPDATE users SET disabled_at='2026-01-01T00:00:00Z' WHERE id=?`, user)
	e.s.EndUser(user)
}

func (e *tunnelEnv) regainUser(user int64) {
	e.t.Helper()
	mustExec(e.t, e.s.db, `UPDATE users SET disabled_at=NULL WHERE id=?`, user)
}

func (e *tunnelEnv) loseGrants(node int64) {
	e.t.Helper()
	e.s.reg.NoteLoss(0, node)
	mustExec(e.t, e.s.db, `DELETE FROM node_workspaces WHERE node_id=?`, node)
	e.s.EndNodes([]int64{node})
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

func (e *tunnelEnv) noOpenStamps() {
	e.t.Helper()
	eventually(e.t, "every stamp to be released", func() bool { return e.s.reg.openStamps() == 0 })
}

func TestAConnectThatReadTheDatabaseBeforeALossIsNotAdmittedAfterItEvenWhenTheAccessCameBack(t *testing.T) {
	for _, tc := range []struct {
		name   string
		lose   func(*tunnelEnv)
		regain func(*tunnelEnv)
	}{
		{"the account was disabled and enabled again", func(e *tunnelEnv) { e.loseUser(1) }, func(e *tunnelEnv) { e.regainUser(1) }},
		{"the last workspace was dropped and granted again", func(e *tunnelEnv) { e.loseGrants(e.node.NodeID) }, func(e *tunnelEnv) { e.regrant(e.node.NodeID, 1, 1) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newTunnelEnv(t)
			p := e.pauseAt("authenticated")
			got := e.postAsync(e.node.Credential)
			p.wait(t)
			tc.lose(e)
			tc.regain(e)
			e.resume("authenticated", p)
			if r := <-got; r.status != 404 || containsTicket(r.body) {
				t.Fatalf("%d %s", r.status, r.body)
			}
			if !e.gone(e.node.NodeID) || e.lastSeen(e.node.NodeID) != nil || e.lastAddress(e.node.NodeID) != nil {
				t.Fatal("a connect that started before the loss was admitted or recorded")
			}
			e.noOpenStamps()
			if r := e.post(e.node.Credential, connectBody); r.status != 201 {
				t.Fatalf("a connect that started after the loss: %d %s", r.status, r.body)
			}
		})
	}
}

func containsTicket(body string) bool {
	return len(body) > 0 && body[:min(len(body), 10)] == `{"ticket":`
}

func TestALossOfAnotherPersonOrAnotherComputerLeavesAPausedConnectAlone(t *testing.T) {
	e := newTunnelEnv(t)
	other := e.secondNode()
	p := e.pauseAt("authenticated")
	got := e.postAsync(e.node.Credential)
	p.wait(t)
	e.loseUser(2)
	e.loseGrants(other.NodeID)
	e.resume("authenticated", p)
	if r := <-got; r.status != 201 {
		t.Fatalf("%d %s", r.status, r.body)
	}
}

func TestAStaleConnectNeverEvictsTheTunnelItWouldReplace(t *testing.T) {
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
	p := e.pauseAt("authenticated")
	got := e.postAsync(e.node.Credential)
	p.wait(t)
	e.s.reg.NoteLoss(0, e.node.NodeID)
	e.resume("authenticated", p)
	if r := <-got; r.status != 404 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if old.closed() || e.gone(e.node.NodeID) {
		t.Fatal("a connect that was already stale ended the tunnel it would have replaced")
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

func TestAReplacementThatTurnsStaleWhileItsPredecessorCloses(t *testing.T) {
	r := NewRegistry()
	unrelated := r.Stamp()
	old, _, err := r.ReserveFor(1, 1, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	closer := &heldCloser{entered: make(chan struct{}, 1), release: make(chan struct{})}
	if !old.Join(closer) {
		t.Fatal("join")
	}
	stamp := r.Stamp()
	done := make(chan error, 1)
	go func() {
		_, _, err := r.ReserveStamped(1, 1, "", old, stamp)
		done <- err
	}()
	<-closer.entered
	r.NoteLoss(0, 1)
	close(closer.release)
	if err := <-done; !errors.Is(err, ErrRefused) {
		t.Fatalf("a replacement that turned stale was installed: %v", err)
	}
	if r.Current(1) != nil {
		t.Fatal("the stale replacement is in the registry")
	}
	stamp.Release()
	if r.openStamps() != 1 {
		t.Fatalf("open stamps %d, want only the unrelated one", r.openStamps())
	}
	unrelated.Release()
	if r.openStamps() != 0 || r.cutoffs() != 0 {
		t.Fatal("stamps or cutoffs left behind")
	}
}

func TestATicketReservedBeforeALossIsNotJoinedAfterItWhenTheAccessCameBack(t *testing.T) {
	e := newTunnelEnv(t, envOptions{tweak: func(s *Service) { s.health = time.Minute }})
	ticket := e.ticket(e.node.Credential)
	p := e.pauseAt("claimed")
	got := make(chan error, 1)
	go func() {
		ws, err := e.dial(e.node.Credential, ticket)
		if ws != nil {
			t.Cleanup(func() { _ = ws.Close() })
		}
		got <- err
	}()
	p.wait(t)
	e.s.reg.NoteLoss(1)
	e.resume("claimed", p)
	eventually(t, "the stale ticket to be given up", func() bool { return e.gone(e.node.NodeID) })
	if e.s.Client(1, e.node.NodeID) != nil {
		t.Fatal("a stale ticket produced a tunnel")
	}
	e.noOpenStamps()
	if err := <-got; err != nil {
		t.Fatal(err)
	}
}

func TestAHealthAnswerThatArrivesAfterALossIsNotPublished(t *testing.T) {
	e := newTunnelEnv(t)
	p := e.pauseAt("publishing")
	n := e.up(e.node.Credential, healthy())
	p.wait(t)
	e.s.reg.NoteLoss(1)
	e.resume("publishing", p)
	eventually(t, "the stale tunnel to close", n.closed)
	if e.s.Client(1, e.node.NodeID) != nil {
		t.Fatal("a tunnel whose connection started before the loss was published")
	}
	if online, _ := e.s.reg.HomeRoute(1, e.node.NodeID); online {
		t.Fatal("the stale tunnel is online")
	}
	e.noOpenStamps()
}

func TestAConnectThatTurnsStaleAfterItReservedStopsBeforeItWritesOrAnswers(t *testing.T) {
	for _, step := range []string{"reserved", "touched"} {
		t.Run(step, func(t *testing.T) {
			e := newTunnelEnv(t)
			p := e.pauseAt(step)
			got := e.postAsync(e.node.Credential)
			p.wait(t)
			e.s.reg.NoteLoss(1)
			e.resume(step, p)
			if r := <-got; r.status != 404 || containsTicket(r.body) {
				t.Fatalf("%d %s", r.status, r.body)
			}
			if step == "reserved" && (e.lastSeen(e.node.NodeID) != nil || e.lastAddress(e.node.NodeID) != nil) {
				t.Fatal("a stale connect wrote the connection's metadata")
			}
			if !e.gone(e.node.NodeID) {
				t.Fatal("a stale connect left a reservation")
			}
			e.noOpenStamps()
		})
	}
}

func TestALossIsSeenAtOnceByEveryReaderOfTheTunnelAndCachedClients(t *testing.T) {
	e := newTunnelEnv(t)
	var asked atomic.Int64
	n := e.upHealthy(1, e.node.NodeID, e.node.Credential, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		healthy().ServeHTTP(w, r)
	}))
	cached := e.s.Client(1, e.node.NodeID)
	before := asked.Load()
	entries := e.s.reg.LoseUser(1)
	if len(entries) != 1 {
		t.Fatalf("lost entries %d", len(entries))
	}
	if e.s.Client(1, e.node.NodeID) != nil {
		t.Fatal("a lost tunnel still has a client")
	}
	if online, _ := e.s.reg.HomeRoute(1, e.node.NodeID); online {
		t.Fatal("a lost tunnel is online")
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
		t.Fatal("the loss closed the socket by itself")
	}
	closeAll(entries)
	eventually(t, "the lost tunnel to close", n.closed)
}

func TestALossOfSeveralComputersIsSeenAtOnceBeforeAnyOfThemIsClosed(t *testing.T) {
	e := newTunnelEnv(t)
	other := e.secondNode()
	e.upHealthy(1, e.node.NodeID, e.node.Credential, healthy())
	e.upHealthy(2, other.NodeID, other.Credential, healthy())
	entries := e.s.reg.LoseNodes([]int64{e.node.NodeID, other.NodeID})
	if len(entries) != 2 || e.s.Client(1, e.node.NodeID) != nil || e.s.Client(2, other.NodeID) != nil {
		t.Fatalf("%d entries lost, and a computer waiting to be closed is still usable", len(entries))
	}
	closeAll(entries)
}

func TestAStaleStampReservesNothing(t *testing.T) {
	r := NewRegistry()
	stamp := r.Stamp()
	r.NoteLoss(0, 4)
	if _, _, err := r.ReserveStamped(4, 1, "", nil, stamp); !errors.Is(err, ErrRefused) || r.Current(4) != nil {
		t.Fatalf("a stale stamp reserved: %v", err)
	}
	if _, _, err := r.ReserveStamped(5, 1, "", nil, stamp); err != nil || r.Current(5) == nil {
		t.Fatalf("a loss of another computer refused this one: %v", err)
	}
}

func TestEveryEndOfAReservationReleasesItsStampAndOnlyItsOwn(t *testing.T) {
	setup := func(t *testing.T, short bool) (*tunnelEnv, *Stamp) {
		var opts []envOptions
		if short {
			opts = append(opts, envOptions{tweak: func(s *Service) { s.reg.lifetime = 100 * time.Millisecond }})
		}
		e := newTunnelEnv(t, opts...)
		return e, e.s.reg.Stamp()
	}
	finish := func(t *testing.T, e *tunnelEnv, unrelated *Stamp) {
		t.Helper()
		eventually(t, "only the unrelated stamp to stay open", func() bool { return e.s.reg.openStamps() == 1 })
		if e.s.reg.isStale(unrelated, 1, 1) {
			t.Fatal("the unrelated stamp went stale")
		}
		unrelated.Release()
		unrelated.Release()
		if e.s.reg.openStamps() != 0 || e.s.reg.cutoffs() != 0 {
			t.Fatal("stamps or cutoffs left behind")
		}
	}
	t.Run("published", func(t *testing.T) {
		e, unrelated := setup(t, false)
		e.upHealthy(1, e.node.NodeID, e.node.Credential, healthy())
		finish(t, e, unrelated)
	})
	t.Run("closed before it joined", func(t *testing.T) {
		e, unrelated := setup(t, false)
		e.ticket(e.node.Credential)
		if e.s.reg.openStamps() != 2 {
			t.Fatalf("a reservation does not hold its stamp: %d open", e.s.reg.openStamps())
		}
		if err := e.s.reg.CloseNode(e.node.NodeID); err != nil {
			t.Fatal(err)
		}
		finish(t, e, unrelated)
	})
	t.Run("expired", func(t *testing.T) {
		e, unrelated := setup(t, true)
		e.ticket(e.node.Credential)
		finish(t, e, unrelated)
	})
	t.Run("a refused connect", func(t *testing.T) {
		e, unrelated := setup(t, false)
		if r := e.post(e.node.Credential, `{"protocol":99,"version":"1"}`); r.status != 426 {
			t.Fatalf("%d", r.status)
		}
		if r := e.post("", connectBody); r.status != 404 {
			t.Fatalf("%d", r.status)
		}
		finish(t, e, unrelated)
	})
	t.Run("the service closes", func(t *testing.T) {
		e, unrelated := setup(t, false)
		e.ticket(e.node.Credential)
		if err := e.s.Close(); err != nil {
			t.Fatal(err)
		}
		finish(t, e, unrelated)
	})
}

func TestTheCutoffsAreBoundedAndPrunedWithTheirStamps(t *testing.T) {
	t.Run("pruned when no older stamp is open", func(t *testing.T) {
		r := NewRegistry()
		older := r.Stamp()
		r.NoteLoss(7, 8)
		newer := r.Stamp()
		if !r.isStale(older, 8, 1) || !r.isStale(older, 1, 7) || r.isStale(newer, 8, 7) {
			t.Fatal("a stamp is stale for the losses after it and never for the ones before it")
		}
		older.Release()
		if r.cutoffs() != 0 || r.isStale(newer, 8, 7) {
			t.Fatal("the cutoffs outlived the stamps they were for")
		}
		newer.Release()
	})
	t.Run("a loss with no stamp open records nothing", func(t *testing.T) {
		r := NewRegistry()
		r.NoteLoss(7, 8)
		if r.cutoffs() != 0 {
			t.Fatal("recorded a cutoff nobody can be older than")
		}
	})
	t.Run("past the bound every older stamp is stale and the table is emptied", func(t *testing.T) {
		r := NewRegistry()
		older := r.Stamp()
		for i := range maxCutoffs + 1 {
			r.NoteLoss(0, int64(i+1))
		}
		if r.cutoffs() != 0 {
			t.Fatalf("%d cutoffs kept past the bound", r.cutoffs())
		}
		newer := r.Stamp()
		if !r.isStale(older, 99999, 99999) || r.isStale(newer, 5, 5) {
			t.Fatal("the floor must refuse older stamps only")
		}
	})
	t.Run("open stamps are bounded", func(t *testing.T) {
		r := NewRegistry()
		var held []*Stamp
		for range maxOpenStamps {
			st := r.Stamp()
			if st == nil {
				t.Fatal("refused under the bound")
			}
			held = append(held, st)
		}
		if r.Stamp() != nil {
			t.Fatal("a stamp past the bound")
		}
		held[0].Release()
		if r.Stamp() == nil {
			t.Fatal("a released slot was not reusable")
		}
	})
}

func TestAConnectIsBusyWhileEveryStampIsHeld(t *testing.T) {
	e := newTunnelEnv(t)
	for range maxOpenStamps {
		if e.s.reg.Stamp() == nil {
			t.Fatal("stamp")
		}
	}
	if r := e.post(e.node.Credential, connectBody); r.status != http.StatusTooManyRequests {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if !e.gone(e.node.NodeID) {
		t.Fatal("a refused connect reserved")
	}
}

func TestAConnectStalledInItsBodyGivesItsStampBackAtTheBodyDeadline(t *testing.T) {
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
	if e.s.reg.openStamps() != 1 {
		t.Fatalf("the stalled connect holds %d stamps, want 1", e.s.reg.openStamps())
	}
	if _, err := fmt.Fprint(conn, "{\"protocol\":"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the stalled connect to give its stamp back", func() bool { return e.s.reg.openStamps() == 0 })
}

func TestTheLossesOfTheLoginAndOfTheComputerRecordTheirCutoff(t *testing.T) {
	t.Run("the person removes the computer", func(t *testing.T) {
		e := newTunnelEnv(t)
		other := e.secondNode()
		st := e.s.reg.Stamp()
		if err := e.s.Revoke(t.Context(), 2, e.node.NodeID); err == nil {
			t.Fatal("another person removed the computer")
		}
		if e.s.reg.isStale(st, e.node.NodeID, 1) {
			t.Fatal("a refused removal recorded a loss")
		}
		if err := e.s.Revoke(t.Context(), 1, e.node.NodeID); err != nil {
			t.Fatal(err)
		}
		if !e.s.reg.isStale(st, e.node.NodeID, 1) || e.s.reg.isStale(st, other.NodeID, 2) {
			t.Fatal("a removal is a loss of that computer only")
		}
	})
	t.Run("the person drops the last workspace, not one of two, and nothing twice", func(t *testing.T) {
		e := newTunnelEnv(t)
		st := e.s.reg.Stamp()
		if w := e.put(1, e.node.NodeID, `{"workspaces":[3]}`); w.Code != 204 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		if e.s.reg.isStale(st, e.node.NodeID, 1) {
			t.Fatal("dropping one of two workspaces is not a loss of the computer")
		}
		if w := e.put(1, e.node.NodeID, `{"workspaces":[]}`); w.Code != 204 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		if !e.s.reg.isStale(st, e.node.NodeID, 1) {
			t.Fatal("dropping the last workspace is a loss of the computer")
		}
		again := e.s.reg.Stamp()
		if w := e.put(1, e.node.NodeID, `{"workspaces":[]}`); w.Code != 204 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		if e.s.reg.isStale(again, e.node.NodeID, 1) {
			t.Fatal("an empty set on a computer that had nothing recorded a loss")
		}
	})
	t.Run("a refused removal of the last workspace records nothing", func(t *testing.T) {
		e := newTunnelEnv(t)
		st := e.s.reg.Stamp()
		if w := e.put(1, e.node.NodeID, `{"workspaces":[1,1]}`); w.Code == 204 {
			t.Fatalf("%d", w.Code)
		}
		if e.s.reg.isStale(st, e.node.NodeID, 1) {
			t.Fatal("a refused change recorded a loss")
		}
	})
}

func TestTheAccountsTransactionsNameTheComputersThatLostTheirLastWorkspace(t *testing.T) {
	f := newFixture(t)
	f.admin(1, 1)
	f.admin(2, 1)
	f.admin(2, 3)
	first := f.granted(1, 3)
	second := f.granted(1)
	var calls [][]int64
	var users []int64
	f.accounts.OnNodesLosing(func(user int64, nodes []int64) {
		users = append(users, user)
		calls = append(calls, slices.Clone(nodes))
	})
	var closed [][]int64
	f.accounts.OnNodesEnded(func(nodes []int64) { closed = append(closed, slices.Clone(nodes)) })
	st := f.s.reg.Stamp()
	if w := f.request("DELETE", "/api/workspaces/1/members/1", "", 1, owner); w.Code != 204 && w.Code != 200 {
		t.Fatalf("removal: %d %s", w.Code, w.Body)
	}
	if len(calls) != 1 || users[0] != 0 || !slices.Equal(calls[0], []int64{second.NodeID}) {
		t.Fatalf("the removal carried users %v nodes %v, want only the computer left with nothing", users, calls)
	}
	if !f.s.reg.isStale(st, second.NodeID, 1) || f.s.reg.isStale(st, first.NodeID, 1) {
		t.Fatal("the carried ids did not reach the registry")
	}
	if len(closed) != 1 || !slices.Equal(closed[0], []int64{second.NodeID}) {
		t.Fatalf("the computers told to end after the commit: %v", closed)
	}
	calls, users = nil, nil
	if w := f.request("DELETE", "/api/workspaces/1/members/1", "", 1, owner); w.Code == 204 || w.Code == 200 || len(calls) != 0 {
		t.Fatalf("a removal of someone who is not a member: %d, hooks %v", w.Code, calls)
	}
}

func TestAnAccountThatIsDisabledOnceIsALossOfThePersonOnce(t *testing.T) {
	f := newFixture(t)
	mustExec(t, f.raw, `INSERT OR IGNORE INTO memberships(workspace_id,user_id,role) VALUES(1,2,'admin'),(2,2,'admin'),(3,2,'admin')`)
	mustExec(t, f.raw, `UPDATE memberships SET role='admin' WHERE user_id=2`)
	f.granted(1, 3)
	var users []int64
	f.accounts.OnNodesLosing(func(user int64, nodes []int64) {
		if len(nodes) != 0 {
			t.Errorf("a person's loss named nodes %v", nodes)
		}
		users = append(users, user)
	})
	st := f.s.reg.Stamp()
	if w := f.request("POST", "/api/workspaces/1/members/1/disable", "", 1, owner); w.Code == 204 || w.Code == 200 {
		t.Fatalf("a member disabled themselves: %d", w.Code)
	}
	if len(users) != 0 || f.s.reg.isStale(st, 0, 1) {
		t.Fatal("a refused disabling recorded a loss")
	}
	if w := f.request("POST", "/api/workspaces/1/members/1/disable", "", 2, "192.0.2.3:1"); w.Code != 204 && w.Code != 200 {
		t.Fatalf("disable: %d %s", w.Code, w.Body)
	}
	if w := f.request("POST", "/api/workspaces/1/members/1/disable", "", 2, "192.0.2.3:1"); w.Code != 204 && w.Code != 200 {
		t.Fatalf("disable again: %d %s", w.Code, w.Body)
	}
	if !slices.Equal(users, []int64{1}) || !f.s.reg.isStale(st, 0, 1) {
		t.Fatalf("the person's loss was carried as %v", users)
	}
}

func TestTheAdminsSwitchCarriesTheComputersLeftWithNothingIntoTheRegistry(t *testing.T) {
	f := newFixture(t)
	f.admin(1, 1)
	first := f.granted(1, 3)
	second := f.granted(1)
	st := f.s.reg.Stamp()
	if got := f.setSwitch(1, 1, "off"); got != 200 {
		t.Fatalf("PATCH = %d", got)
	}
	if !f.s.reg.isStale(st, second.NodeID, 1) || f.s.reg.isStale(st, first.NodeID, 1) {
		t.Fatal("the switch must make stale the computer left with nothing and not the one with another workspace")
	}
	again := f.s.reg.Stamp()
	if got := f.setSwitch(1, 1, "allowed"); got != 200 {
		t.Fatalf("PATCH = %d", got)
	}
	if f.s.reg.isStale(again, second.NodeID, 1) {
		t.Fatal("turning the switch on is not a loss")
	}
}

func TestAnAccountThatAsksToBeDeletedIsALossOfThePerson(t *testing.T) {
	f := newFixture(t)
	f.granted(1, 3)
	var users []int64
	f.accounts.OnNodesLosing(func(user int64, nodes []int64) { users = append(users, user) })
	st := f.s.reg.Stamp()
	if w := f.request("POST", "/api/me/deletion", `{"password":"wrong"}`, 1, owner); w.Code == 202 || len(users) != 0 || f.s.reg.isStale(st, 0, 1) {
		t.Fatalf("a refused request: %d, losses %v", w.Code, users)
	}
	if w := f.request("POST", "/api/me/deletion", fmt.Sprintf(`{"password":%q}`, testPassword), 1, owner); w.Code != 202 {
		t.Fatalf("deletion: %d %s", w.Code, w.Body)
	}
	if !slices.Equal(users, []int64{1}) || !f.s.reg.isStale(st, 0, 1) {
		t.Fatalf("the loss was carried as %v", users)
	}
}

func TestAPublishedTunnelIsNotRefusedByLossesOfOthersAfterItsStampWasReleased(t *testing.T) {
	e := newTunnelEnv(t)
	n := e.upHealthy(1, e.node.NodeID, e.node.Credential, healthy())
	held := e.s.reg.Stamp()
	for i := range maxCutoffs + 1 {
		e.s.reg.NoteLoss(0, int64(1000+i))
	}
	if n.closed() || e.s.Client(1, e.node.NodeID) == nil || !e.s.reg.Current(e.node.NodeID).Open() {
		t.Fatal("a loss of other computers refused a tunnel that had been published")
	}
	held.Release()
}

func TestAConnectWhoseStampWasTakenBetweenTheRecordAndTheCommitIsStaleToo(t *testing.T) {
	for _, tc := range []struct {
		name   string
		record func(*tunnelEnv)
		commit func(*tunnelEnv)
		regain func(*tunnelEnv)
	}{
		{"a person", func(e *tunnelEnv) { e.s.reg.NoteLoss(1) }, func(e *tunnelEnv) {
			mustExec(t, e.s.db, `UPDATE users SET disabled_at='2026-01-01T00:00:00Z' WHERE id=1`)
			e.s.EndUser(1)
		}, func(e *tunnelEnv) { e.regainUser(1) }},
		{"a computer", func(e *tunnelEnv) { e.s.reg.NoteLoss(0, e.node.NodeID) }, func(e *tunnelEnv) {
			mustExec(t, e.s.db, `DELETE FROM node_workspaces WHERE node_id=?`, e.node.NodeID)
			e.s.EndNodes([]int64{e.node.NodeID})
		}, func(e *tunnelEnv) { e.regrant(e.node.NodeID, 1, 1) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newTunnelEnv(t)
			tc.record(e)
			p := e.pauseAt("authenticated")
			got := e.postAsync(e.node.Credential)
			p.wait(t)
			tc.commit(e)
			tc.regain(e)
			e.resume("authenticated", p)
			if r := <-got; r.status != 404 || containsTicket(r.body) {
				t.Fatalf("%d %s", r.status, r.body)
			}
			if !e.gone(e.node.NodeID) {
				t.Fatal("a connect that read the database before the commit was admitted after it")
			}
		})
	}
}
