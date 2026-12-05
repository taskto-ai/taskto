package nodes

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func (f *fixture) admin(user, workspace int) {
	f.t.Helper()
	mustExec(f.t, f.raw, `UPDATE memberships SET role='admin' WHERE workspace_id=? AND user_id=?`, workspace, user)
}

func (f *fixture) setSwitch(user, workspace int, value string) int {
	f.t.Helper()
	return f.request("PATCH", fmt.Sprintf("/api/workspaces/%d", workspace), fmt.Sprintf(`{"nodes":%q}`, value), user, owner).Code
}

func (f *fixture) nodesSetting(workspace int) string {
	f.t.Helper()
	var v string
	if err := f.raw.QueryRow(`SELECT nodes FROM workspaces WHERE id=?`, workspace).Scan(&v); err != nil {
		f.t.Fatal(err)
	}
	return v
}

func (f *fixture) record(t *testing.T) func() [][]int64 {
	var mu sync.Mutex
	var calls [][]int64
	f.accounts.OnNodesEnded(func(nodes []int64) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, slices.Clone(nodes))
	})
	return func() [][]int64 {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(calls)
	}
}

func switchEvents(t *testing.T, f *fixture) []string {
	t.Helper()
	rows, err := f.raw.Query(`SELECT action || ':' || COALESCE(workspace_id,'') || ':' || COALESCE(actor_id,'') || ':' || details FROM audit_events WHERE action IN ('workspace_updated','node_workspaces_changed') ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func TestOnlyAnAdminOfTheWorkspaceChangesTheSwitch(t *testing.T) {
	f := newFixture(t)
	f.admin(2, 2)
	f.admin(1, 1)
	n := f.granted(1, 3)
	ended := f.record(t)
	before := len(switchEvents(t, f))
	for _, tc := range []struct {
		name      string
		user      int
		workspace int
		body      string
		want      int
	}{
		{"a member who is not an admin", 2, 1, `{"nodes":"off"}`, 403},
		{"an admin of another workspace who is not a member of this one", 2, 3, `{"nodes":"off"}`, 404},
		{"a value that is not a choice", 1, 1, `{"nodes":"maybe"}`, 400},
		{"a number", 1, 1, `{"nodes":1}`, 400},
		{"nobody signed in", 0, 1, `{"nodes":"off"}`, 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := f.request("PATCH", fmt.Sprintf("/api/workspaces/%d", tc.workspace), tc.body, tc.user, owner).Code; got != tc.want {
				t.Fatalf("status %d, want %d", got, tc.want)
			}
		})
	}
	if got := grants(t, f.raw, n.NodeID); !slices.Equal(got, []int64{1, 3}) {
		t.Fatalf("grants %v after refused changes", got)
	}
	if len(switchEvents(t, f)) != before || len(ended()) != 0 || f.nodesSetting(1) != "allowed" || f.nodesSetting(3) != "allowed" {
		t.Fatal("a refused change was recorded, called a hook or changed the setting")
	}
}

func TestTurningItOffDropsTheWorkspaceFromEveryComputerAndAuditsEachOne(t *testing.T) {
	f := newFixture(t)
	f.admin(1, 1)
	first := f.granted(1, 3)
	second := f.granted(1)
	ended := f.record(t)
	if got := f.setSwitch(1, 1, "off"); got != 200 {
		t.Fatalf("PATCH = %d", got)
	}
	if f.nodesSetting(1) != "off" {
		t.Fatal("the setting did not change")
	}
	if got := grants(t, f.raw, first.NodeID); !slices.Equal(got, []int64{3}) {
		t.Fatalf("the computer with two workspaces has %v", got)
	}
	if got := grants(t, f.raw, second.NodeID); len(got) != 0 {
		t.Fatalf("the computer with one workspace has %v", got)
	}
	if got := ended(); len(got) != 1 || !slices.Equal(got[0], []int64{second.NodeID}) {
		t.Fatalf("the hook carried %v, want only the computer left with nothing", got)
	}
	events := switchEvents(t, f)
	got := events[len(events)-3:]
	drop := `node_workspaces_changed:1:1:{"allowed":false}`
	if got[0] != drop || got[1] != drop || got[2] != `workspace_updated:1:1:{"allowed":false,"fields":["nodes"]}` {
		t.Fatalf("audit %v", got)
	}
	var targets []int64
	rows, err := f.raw.Query(`SELECT target_id FROM audit_events WHERE action='node_workspaces_changed' AND workspace_id=1 AND details='{"allowed":false}' ORDER BY target_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		targets = append(targets, id)
	}
	if want := []int64{first.NodeID, second.NodeID}; !slices.Equal(targets, want) {
		t.Fatalf("each drop is audited once, for its own computer: %v, want %v", targets, want)
	}
}

func TestTurningItOffIsOneTransaction(t *testing.T) {
	f := newFixture(t)
	f.admin(1, 1)
	n := f.granted(1)
	mustExec(t, f.raw, `CREATE TRIGGER refuse_workspace_updated BEFORE INSERT ON audit_events WHEN NEW.action='workspace_updated' BEGIN SELECT RAISE(ABORT,'no'); END`)
	ended := f.record(t)
	if got := f.setSwitch(1, 1, "off"); got != 500 {
		t.Fatalf("PATCH = %d", got)
	}
	if f.nodesSetting(1) != "allowed" || !slices.Equal(grants(t, f.raw, n.NodeID), []int64{1}) || len(ended()) != 0 {
		t.Fatal("a failed change left a half: setting, grants or hook")
	}
	for _, e := range switchEvents(t, f) {
		if strings.HasPrefix(e, "node_workspaces_changed:1:1:{\"allowed\":false}") {
			t.Fatalf("a rolled back change left an audit row: %s", e)
		}
	}
}

func TestTheSchemaDropsAndRefusesGrantsWhateverWritesIt(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1, 3)
	mustExec(t, f.raw, `UPDATE workspaces SET nodes='off' WHERE id=1`)
	if got := grants(t, f.raw, n.NodeID); !slices.Equal(got, []int64{3}) {
		t.Fatalf("a writer that turned it off left %v", got)
	}
	if _, err := f.raw.Exec(`INSERT INTO node_workspaces(node_id,workspace_id,user_id) VALUES(?,1,1)`, n.NodeID); err == nil {
		t.Fatal("a grant was inserted in a workspace where computers are off")
	}
	mustExec(t, f.raw, `UPDATE workspaces SET nodes='allowed' WHERE id=1`)
	if got := grants(t, f.raw, n.NodeID); !slices.Equal(got, []int64{3}) {
		t.Fatalf("turning it on restored %v", got)
	}
	mustExec(t, f.raw, `UPDATE workspaces SET nodes='off' WHERE id=2`)
	if _, err := f.raw.Exec(`UPDATE node_workspaces SET workspace_id=2 WHERE node_id=? AND workspace_id=3`, n.NodeID); err == nil {
		t.Fatal("a grant was moved into a workspace where computers are off")
	}
}

func TestAnOffWorkspaceCannotBePairedOrAdded(t *testing.T) {
	f := newFixture(t)
	f.admin(1, 1)
	if f.setSwitch(1, 1, "off") != 200 {
		t.Fatal("switch")
	}
	pending := f.pair(1, "192.0.2.4:1")
	confirm := func(user int, node int64, workspaces ...int64) int {
		body := fmt.Sprintf(`{"password":%q,"workspaces":%s}`, testPassword, ids(workspaces))
		return f.request("POST", fmt.Sprintf("/api/me/nodes/%d/confirm", node), body, user, owner).Code
	}
	w := f.request("POST", fmt.Sprintf("/api/me/nodes/%d/confirm", pending.NodeID), fmt.Sprintf(`{"password":%q,"workspaces":[1,3]}`, testPassword), 1, owner)
	if w.Code != 409 || !strings.Contains(w.Body.String(), `"nodes_off"`) {
		t.Fatalf("confirm with an off workspace: %d %s", w.Code, w.Body)
	}
	var confirmedAt *int64
	if err := f.raw.QueryRow(`SELECT confirmed_at FROM nodes WHERE id=?`, pending.NodeID).Scan(&confirmedAt); err != nil || confirmedAt != nil {
		t.Fatalf("the refused confirmation changed the node: %v %v", confirmedAt, err)
	}
	if got := confirm(1, pending.NodeID, 3); got != 204 {
		t.Fatalf("confirming with an allowed workspace: %d", got)
	}
	if got := grants(t, f.raw, pending.NodeID); !slices.Equal(got, []int64{3}) {
		t.Fatalf("grants %v", got)
	}

	adds := f.put(1, pending.NodeID, f.withPassword(1, 3))
	if adds.Code != 409 || !strings.Contains(adds.Body.String(), `"nodes_off"`) {
		t.Fatalf("adding an off workspace: %d %s", adds.Code, adds.Body)
	}
	if got := f.put(1, pending.NodeID, `{"workspaces":[3]}`); got.Code != 204 {
		t.Fatalf("saving the same set: %d", got.Code)
	}
	if got := f.put(1, pending.NodeID, `{"workspaces":[]}`); got.Code != 204 {
		t.Fatalf("removing: %d", got.Code)
	}

	other := f.pair(2, "192.0.2.5:1")
	if got := confirm(2, other.NodeID, 1); got != 409 {
		t.Fatalf("a member of the off workspace: %d", got)
	}
	if got := confirm(2, other.NodeID, 3); got != 404 {
		t.Fatalf("a person who is not a member of the workspace is told so: %d", got)
	}
}

func TestASetReadAsNoAdditionThatMeetsAnOffWorkspaceIsTheSwitchNotThePassword(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1, 3)
	for _, tc := range []struct {
		name string
		off  bool
		want error
	}{{"allowed", false, ErrReauthRequired}, {"off", true, ErrNodesOff}} {
		t.Run(tc.name, func(t *testing.T) {
			mustExec(t, f.raw, `UPDATE workspaces SET nodes='allowed' WHERE id=2`)
			mustExec(t, f.raw, `DELETE FROM node_workspaces WHERE node_id=? AND workspace_id=2`, n.NodeID)
			if tc.off {
				mustExec(t, f.raw, `UPDATE workspaces SET nodes='off' WHERE id=2`)
			}
			err := f.s.write(t.Context(), func(tx *sql.Tx) error {
				return discardLost(f.s.setWorkspacesIn(t.Context(), tx, 1, n.NodeID, []int64{1, 2, 3}, false))
			})
			if !errors.Is(err, tc.want) {
				t.Fatalf("err %v, want %v", err, tc.want)
			}
		})
	}
}

func TestASetReadAsNoAdditionIsRefusedForTheFirstWorkspaceThatCannotBeAddedWhateverComesBefore(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, f *fixture)
		want  error
	}{
		{"an allowed workspace missing before an off one", func(t *testing.T, f *fixture) {
			mustExec(t, f.raw, `UPDATE workspaces SET nodes='off' WHERE id=2`)
		}, ErrNodesOff},
		{"an allowed workspace missing before one the caller left", func(t *testing.T, f *fixture) {
			mustExec(t, f.raw, `DELETE FROM memberships WHERE workspace_id=2 AND user_id=1`)
		}, ErrRefused},
		{"only allowed workspaces missing", func(t *testing.T, f *fixture) {}, ErrReauthRequired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			n := f.granted(1, 3)
			mustExec(t, f.raw, `DELETE FROM node_workspaces WHERE node_id=? AND workspace_id=1`, n.NodeID)
			tc.setup(t, f)
			err := f.s.write(t.Context(), func(tx *sql.Tx) error {
				return discardLost(f.s.setWorkspacesIn(t.Context(), tx, 1, n.NodeID, []int64{1, 2, 3}, false))
			})
			if !errors.Is(err, tc.want) {
				t.Fatalf("err %v, want %v", err, tc.want)
			}
		})
	}
}

func TestAConfirmationNamingAWorkspaceTwiceIsRefusedEvenWhenItIsOff(t *testing.T) {
	f := newFixture(t)
	mustExec(t, f.raw, `UPDATE workspaces SET nodes='off' WHERE id=2`)
	pending := f.pair(1, "192.0.2.6:1")
	err := f.s.write(t.Context(), func(tx *sql.Tx) error {
		return f.s.confirmIn(t.Context(), tx, 1, pending.NodeID, []int64{2, 2})
	})
	if !errors.Is(err, ErrRefused) {
		t.Fatalf("err %v, want %v", err, ErrRefused)
	}
}

func TestANullSwitchIsRefusedLikeAnyOtherBadValue(t *testing.T) {
	f := newFixture(t)
	f.admin(1, 1)
	before := len(switchEvents(t, f))
	for _, body := range []string{`{"nodes":null}`, `{"nodes":""}`, `{"nodes":true}`} {
		if got := f.request("PATCH", "/api/workspaces/1", body, 1, owner).Code; got != 400 {
			t.Fatalf("%s = %d, want 400", body, got)
		}
	}
	if len(switchEvents(t, f)) != before || f.nodesSetting(1) != "allowed" {
		t.Fatal("a refused change was recorded or changed the setting")
	}
}

func TestTheListIsReadWhileAnotherWriteHoldsTheDatabase(t *testing.T) {
	f := newFixture(t)
	f.granted(1)
	tx, err := f.raw.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(t.Context(), `UPDATE workspaces SET nodes='off' WHERE id=2`); err != nil {
		t.Fatal(err)
	}
	w := f.request("GET", "/api/me/nodes", "", 1, owner)
	if w.Code != 200 {
		t.Fatalf("GET = %d %s", w.Code, w.Body)
	}
	var l NodeList
	if err := json.Unmarshal(w.Body.Bytes(), &l); err != nil {
		t.Fatal(err)
	}
	if len(l.Nodes) != 1 || len(l.WorkspacesOff) != 0 {
		t.Fatalf("the list shows %d computers and %v off, want the committed state", len(l.Nodes), l.WorkspacesOff)
	}
}

func TestEndNodesClosesWhateverTheDatabaseSaysByThen(t *testing.T) {
	e := newTunnelEnv(t)
	node := e.node.NodeID
	n := e.upHealthy(1, node, e.node.Credential, healthy())
	f := e.fixture
	f.admin(1, 1)
	f.admin(1, 3)
	mustExec(t, e.s.db, `UPDATE workspaces SET nodes='off' WHERE id=1`)
	mustExec(t, e.s.db, `UPDATE workspaces SET nodes='off' WHERE id=3`)
	mustExec(t, e.s.db, `INSERT INTO node_workspaces(node_id,workspace_id,user_id) VALUES(?,2,1)`, node)
	mustExec(t, e.s.db, `UPDATE nodes SET loss_epoch=loss_epoch+1 WHERE id=?`, node)
	e.s.EndNodes([]int64{node})
	eventually(t, "the tunnel to close although the node was granted another workspace meanwhile", func() bool { return e.gone(node) })
	eventually(t, "the node's side to close", n.closed)
}

func TestTheLastWorkspaceOffEndsTheTunnelAndAComputerWithAnotherKeepsIt(t *testing.T) {
	e := newTunnelEnv(t, envOptions{tweak: func(s *Service) { s.poll = time.Hour }})
	node := e.node.NodeID
	e.admin(1, 1)
	e.admin(1, 3)
	n := e.upHealthy(1, node, e.node.Credential, healthy())
	if got := e.setSwitch(1, 1, "off"); got != 200 {
		t.Fatalf("PATCH = %d", got)
	}
	if n.closed() || e.s.Client(1, node) == nil {
		t.Fatal("a computer that still serves a workspace lost its tunnel")
	}
	if got := e.setSwitch(1, 3, "off"); got != 200 {
		t.Fatalf("PATCH = %d", got)
	}
	eventually(t, "the tunnel to end", func() bool { return e.gone(node) })
	eventually(t, "the node's side to close", n.closed)
	if got := e.post(e.node.Credential, connectBody); got.status != 403 || !strings.Contains(got.body, "node_no_workspaces") {
		t.Fatalf("a reconnect with nothing to serve: %d %s", got.status, got.body)
	}
}

func TestTheListSaysOnlineLastConnectionAndWhereComputersAreOff(t *testing.T) {
	e := newTunnelEnv(t)
	node := e.node.NodeID
	other := e.secondNode()
	pending := e.pair(1, "192.0.2.8:1")
	read := func(user int) NodeList {
		t.Helper()
		w := e.request("GET", "/api/me/nodes", "", user, owner)
		if w.Code != 200 {
			t.Fatalf("GET = %d %s", w.Code, w.Body)
		}
		var l NodeList
		if err := json.Unmarshal(w.Body.Bytes(), &l); err != nil {
			t.Fatal(err)
		}
		return l
	}
	find := func(l NodeList, id int64) Node {
		for _, n := range l.Nodes {
			if n.ID == id {
				return n
			}
		}
		t.Fatalf("node %d is not listed", id)
		return Node{}
	}
	first := find(read(1), node)
	if first.Online || first.LastSeenAt != nil || first.LastAddress != nil {
		t.Fatalf("a computer that never connected: %+v", first)
	}
	e.upHealthy(1, node, e.node.Credential, healthy())
	first = find(read(1), node)
	if !first.Online || first.LastSeenAt == nil || *first.LastSeenAt != clockBase.Format("2006-01-02T15:04:05Z") || first.LastAddress == nil || *first.LastAddress != "127.0.0.1" {
		t.Fatalf("a connected computer: %+v", first)
	}
	if find(read(1), pending.NodeID).Online {
		t.Fatal("a pending computer is online")
	}
	for _, n := range read(1).Nodes {
		if n.ID == other.NodeID {
			t.Fatal("another person's computer is listed")
		}
	}
	if got := find(read(2), other.NodeID); got.Online || got.LastSeenAt != nil {
		t.Fatalf("another person's computer with no tunnel: %+v", got)
	}
	if err := e.s.reg.CloseNode(node); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the computer to be offline", func() bool { return !find(read(1), node).Online })
	if after := find(read(1), node); after.LastSeenAt == nil {
		t.Fatal("going offline forgot the last connection")
	}

	e.admin(1, 1)
	e.admin(2, 2)
	e.setSwitch(1, 1, "off")
	if got := read(1).WorkspacesOff; !slices.Equal(got, []int64{1}) {
		t.Fatalf("off for the owner: %v", got)
	}
	if got := read(2).WorkspacesOff; !slices.Equal(got, []int64{1}) {
		t.Fatalf("off for a member of it: %v", got)
	}
	mustExec(t, e.raw, `DELETE FROM memberships WHERE workspace_id=1 AND user_id=2`)
	if got := read(2).WorkspacesOff; len(got) != 0 {
		t.Fatalf("a workspace the person is not in: %v", got)
	}
}
