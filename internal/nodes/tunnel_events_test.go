package nodes

import (
	"fmt"
	"testing"
	"time"
)

func newEventEnv(t *testing.T) *tunnelEnv {
	t.Helper()
	e := newTunnelEnv(t, envOptions{tweak: func(s *Service) { s.poll = time.Hour }})
	mustExec(t, e.s.db, `INSERT INTO memberships(workspace_id,user_id,role) VALUES(3,2,'member')`)
	mustExec(t, e.s.db, `UPDATE memberships SET role='admin' WHERE user_id=2`)
	return e
}

func (e *tunnelEnv) asAdmin(method, path, body string) int {
	e.t.Helper()
	return e.request(method, path, body, 2, "192.0.2.1:1").Code
}

func (e *tunnelEnv) asOwner(method, path, body string) int {
	e.t.Helper()
	return e.request(method, path, body, 1, "192.0.2.1:1").Code
}

func (e *tunnelEnv) stays(n *liveNode, node int64) bool {
	return !n.closed() && e.s.Client(1, node) != nil && !e.gone(node)
}

func TestAccountLossEndsTheTunnelAtOnceAndNotAtTheNextPoll(t *testing.T) {
	for _, tc := range []struct {
		name string
		act  func(e *tunnelEnv) int
		want int
	}{
		{"the account is disabled", func(e *tunnelEnv) int { return e.asAdmin("POST", "/api/workspaces/1/members/1/disable", "") }, 204},
		{"a deletion is requested", func(e *tunnelEnv) int {
			return e.asOwner("POST", "/api/me/deletion", fmt.Sprintf(`{"password":%q}`, testPassword))
		}, 202},
		{"the account is disabled and enabled again before anyone reads", func(e *tunnelEnv) int {
			code := e.asAdmin("POST", "/api/workspaces/1/members/1/disable", "")
			if e.asAdmin("POST", "/api/workspaces/1/members/1/enable", "") != 204 {
				return 0
			}
			return code
		}, 204},
		{"the owner takes the last workspace off the computer", func(e *tunnelEnv) int {
			path := fmt.Sprintf("/api/me/nodes/%d/workspaces", e.node.NodeID)
			if code := e.asOwner("PUT", path, `{"workspaces":[3]}`); code != 204 {
				return code
			}
			if !e.stays(e.live, e.node.NodeID) {
				e.t.Fatal("keeping one of two workspaces ended the tunnel")
			}
			return e.asOwner("PUT", path, `{"workspaces":[]}`)
		}, 204},
		{"the person is removed from the last workspace the node serves", func(e *tunnelEnv) int {
			if code := e.asAdmin("DELETE", "/api/workspaces/3/members/1", ""); code != 204 {
				return code
			}
			if !e.stays(e.live, e.node.NodeID) {
				e.t.Fatal("leaving one of two workspaces ended the tunnel")
			}
			return e.asAdmin("DELETE", "/api/workspaces/1/members/1", "")
		}, 204},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEventEnv(t)
			e.live = e.upHealthy(1, e.node.NodeID, e.node.Credential, healthy())
			other := e.secondNode()
			otherLive := e.upHealthy(2, other.NodeID, other.Credential, healthy())
			if got := tc.act(e); got != tc.want {
				t.Fatalf("the change answered %d", got)
			}
			eventually(t, "the tunnel to end without waiting for the poll", func() bool { return e.gone(e.node.NodeID) })
			eventually(t, "the node's side to close", e.live.closed)
			if otherLive.closed() || e.s.Client(2, other.NodeID) == nil {
				t.Fatal("another person's tunnel was ended")
			}
		})
	}
}

func TestAChangeThatLosesNothingEndsNothing(t *testing.T) {
	for _, tc := range []struct {
		name string
		act  func(e *tunnelEnv) int
	}{
		{"one of two workspaces is left", func(e *tunnelEnv) int { return e.asAdmin("DELETE", "/api/workspaces/3/members/1", "") }},
		{"the password changes", func(e *tunnelEnv) int {
			return e.asOwner("POST", "/api/me/password", fmt.Sprintf(`{"current_password":%q,"new_password":"another fake test password"}`, testPassword))
		}},
		{"an account that was not disabled is enabled", func(e *tunnelEnv) int { return e.asAdmin("POST", "/api/workspaces/1/members/1/enable", "") }},
		{"an event for a person who lost nothing", func(e *tunnelEnv) int { e.s.Recheck(1); return 0 }},
		{"the owner takes one of two workspaces off the computer", func(e *tunnelEnv) int {
			return e.asOwner("PUT", fmt.Sprintf("/api/me/nodes/%d/workspaces", e.node.NodeID), `{"workspaces":[1]}`)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEventEnv(t)
			n := e.upHealthy(1, e.node.NodeID, e.node.Credential, healthy())
			tc.act(e)
			if !e.stays(n, e.node.NodeID) {
				t.Fatal("a tunnel that lost nothing was ended")
			}
		})
	}
}

func TestARefusedChangeEndsNothing(t *testing.T) {
	e := newEventEnv(t)
	n := e.upHealthy(1, e.node.NodeID, e.node.Credential, healthy())
	for _, c := range []struct{ method, path string }{
		{"POST", "/api/workspaces/1/members/1/disable"},
		{"DELETE", "/api/workspaces/1/members/1"},
	} {
		if code := e.asOwner(c.method, c.path, ""); code < 400 {
			t.Fatalf("%s %s by a member answered %d", c.method, c.path, code)
		}
	}
	if !e.stays(n, e.node.NodeID) {
		t.Fatal("a refused change ended the tunnel")
	}
}

func TestTheRegistryListsOnlyOnePersonsReservations(t *testing.T) {
	r := NewRegistry()
	for node, user := range map[int64]int64{1: 10, 2: 20, 3: 10} {
		if _, _, err := r.Reserve(node, user, nil); err != nil {
			t.Fatal(err)
		}
	}
	got := r.ForUser(10)
	if len(got) != 2 || got[0].user != 10 || got[1].user != 10 {
		t.Fatalf("a person's reservations: %d", len(got))
	}
	if len(r.ForUser(30)) != 0 {
		t.Fatal("a person with none has some")
	}
}

func TestAPollThatCannotReadTheDatabaseKeepsAPublishedTunnelOnline(t *testing.T) {
	e := newTunnelEnv(t)
	n := e.upHealthy(1, e.node.NodeID, e.node.Credential, healthy())
	failed := e.pauseAt("poll-read-failed")
	if err := e.s.db.Close(); err != nil {
		t.Fatal(err)
	}
	failed.wait(t)
	if e.gone(e.node.NodeID) || n.closed() || e.s.Client(1, e.node.NodeID) == nil {
		t.Fatal("a poll that could not read the database ended a published tunnel")
	}
	e.resume("poll-read-failed", failed)
	next := e.pauseAt("poll-read-failed")
	next.wait(t)
	if e.gone(e.node.NodeID) || n.closed() || e.s.Client(1, e.node.NodeID) == nil {
		t.Fatal("a failed poll ended a published tunnel after it had finished")
	}
	e.resume("poll-read-failed", next)
}

func TestARecheckThatCannotReadTheDatabaseEndsTheTunnel(t *testing.T) {
	e := newEventEnv(t)
	e.upHealthy(1, e.node.NodeID, e.node.Credential, healthy())
	if err := e.s.db.Close(); err != nil {
		t.Fatal(err)
	}
	e.s.Recheck(1)
	if !e.gone(e.node.NodeID) {
		t.Fatal("a tunnel stayed up with no evidence of its access")
	}
}

func TestTheHooksRunOnceAfterACommitAndNeverAfterARefusalOrAPasswordChange(t *testing.T) {
	e := newEventEnv(t)
	var ended, removed []int64
	e.accounts.OnAccountEnded(func(user int64) { ended = append(ended, user) })
	e.accounts.OnMembershipRemoved(func(user int64) { removed = append(removed, user) })
	e.asOwner("POST", "/api/workspaces/1/members/1/disable", "")
	e.asOwner("DELETE", "/api/workspaces/1/members/1", "")
	e.asOwner("POST", "/api/me/password", fmt.Sprintf(`{"current_password":%q,"new_password":"another fake test password"}`, testPassword))
	e.asOwner("POST", "/api/me/deletion", `{"password":"wrong"}`)
	e.asAdmin("POST", "/api/workspaces/1/members/2/disable", "")
	e.asAdmin("DELETE", "/api/workspaces/1/members/9", "")
	if len(ended) != 0 || len(removed) != 0 {
		t.Fatalf("a refused change or a password change ran a hook: %v %v", ended, removed)
	}
	e.asAdmin("DELETE", "/api/workspaces/3/members/1", "")
	e.asAdmin("POST", "/api/workspaces/1/members/1/disable", "")
	if len(removed) != 1 || removed[0] != 1 || len(ended) != 1 || ended[0] != 1 {
		t.Fatalf("hooks after the commits: %v %v", ended, removed)
	}
}

func TestAnEndedAccountEndsItsTunnelsEvenWhenAccessIsAlreadyGivenBack(t *testing.T) {
	e := newEventEnv(t)
	n := e.upHealthy(1, e.node.NodeID, e.node.Credential, healthy())
	other := e.secondNode()
	otherLive := e.upHealthy(2, other.NodeID, other.Credential, healthy())
	mustExec(t, e.s.db, `UPDATE users SET node_loss_epoch=node_loss_epoch+1 WHERE id=1`)
	e.s.EndUser(1)
	if !e.gone(e.node.NodeID) {
		t.Fatal("a tunnel of an account that was disabled survived because it was enabled again")
	}
	eventually(t, "the node's side to close", n.closed)
	if otherLive.closed() || e.s.Client(2, other.NodeID) == nil {
		t.Fatal("another person's tunnel was ended")
	}
	if got := e.post(e.node.Credential, connectBody); got.status != 201 {
		t.Fatalf("the node cannot connect again: %d", got.status)
	}
}
