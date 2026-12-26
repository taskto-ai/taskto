package nodes

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

type refusedState struct {
	name   string
	enter  func(t *testing.T, e *tunnelEnv)
	status int
	code   string
}

func refusedStates() []refusedState {
	return []refusedState{
		{"removed", func(t *testing.T, e *tunnelEnv) {
			if err := e.s.Revoke(t.Context(), 1, e.node.NodeID); err != nil {
				t.Fatal(err)
			}
		}, 403, "node_revoked"},
		{"disabled", func(t *testing.T, e *tunnelEnv) {
			mustExec(t, e.s.db, `UPDATE users SET disabled_at='2026-01-01T00:00:00Z' WHERE id=1`)
		}, 403, "nodes_disabled"},
		{"being deleted", func(t *testing.T, e *tunnelEnv) {
			mustExec(t, e.s.db, `INSERT INTO account_deletions(user_id,requested_at,purge_at) VALUES(1,'2026-01-01T00:00:00Z','2026-02-01T00:00:00Z')`)
		}, 403, "nodes_disabled"},
		{"no workspace", func(t *testing.T, e *tunnelEnv) { mustExec(t, e.s.db, `DELETE FROM node_workspaces`) }, 403, "node_no_workspaces"},
	}
}

func (e *tunnelEnv) auditRows() int {
	e.t.Helper()
	var n int
	if err := e.s.db.QueryRow(`SELECT COUNT(*) FROM audit_events`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *tunnelEnv) getTunnel(credential, ticket string) reply {
	e.t.Helper()
	req, err := http.NewRequest(http.MethodGet, e.srv.URL+"/node/tunnel", nil)
	if err != nil {
		e.t.Fatal(err)
	}
	if credential != "" {
		req.Header.Set("Authorization", "Bearer "+credential)
	}
	req.Header.Set("X-Taskto-Tunnel-Ticket", ticket)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return reply{resp.StatusCode, string(data)}
}

func TestATypedRefusalHasTheAPIEnvelopeAndIsNeverCached(t *testing.T) {
	for _, st := range refusedStates() {
		t.Run(st.name, func(t *testing.T) {
			e := newTunnelEnv(t)
			st.enter(t, e)
			req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/node/connect", strings.NewReader(connectBody))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+e.node.Credential)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			data, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != st.status || resp.Header.Get("Content-Type") != "application/json" || resp.Header.Get("Cache-Control") != "no-store" || !strings.Contains(string(data), `"code":"`+st.code+`"`) || strings.Contains(string(data), e.node.Credential) {
				t.Fatalf("%d %v %s", resp.StatusCode, resp.Header, data)
			}
		})
	}
}

func TestOnlyTheConnectRouteGivesATypedRefusal(t *testing.T) {
	for _, st := range refusedStates() {
		t.Run(st.name, func(t *testing.T) {
			e := newTunnelEnv(t)
			ticket := e.ticket(e.node.Credential)
			unknown := e.getTunnel(strings.Repeat("a", credentialLength), ticket)
			st.enter(t, e)
			got := e.getTunnel(e.node.Credential, ticket)
			if got != unknown || got.status != http.StatusNotFound {
				t.Fatalf("the upgrade route told %+v, an unknown credential gets %+v", got, unknown)
			}
		})
	}
}

func TestAPendingComputerIsToldItWaitsAndAnUnknownCredentialNothing(t *testing.T) {
	e := newTunnelEnv(t)
	unknown := e.post(strings.Repeat("a", credentialLength), connectBody)
	if unknown.status != http.StatusNotFound || strings.Contains(unknown.body, "node_") {
		t.Fatalf("unknown %+v", unknown)
	}
	pending := e.pair(1, "192.0.2.9:1")
	if got := e.post(pending.Credential, connectBody); got.status != http.StatusForbidden || !strings.Contains(got.body, `"code":"node_no_workspaces"`) {
		t.Fatalf("pending %+v", got)
	}
	if !e.gone(pending.NodeID) {
		t.Fatal("a pending computer got a tunnel")
	}
	mustExec(t, e.s.db, `DELETE FROM nodes WHERE id=?`, pending.NodeID)
	if got := e.post(pending.Credential, connectBody); got != unknown {
		t.Fatalf("a pending computer that expired: %+v", got)
	}
}

func TestATypedRefusalChangesNothing(t *testing.T) {
	for _, st := range refusedStates() {
		t.Run(st.name, func(t *testing.T) {
			e := newTunnelEnv(t)
			st.enter(t, e)
			before, audit := e.snapshot(), e.auditRows()
			for range 2 {
				if got := e.post(e.node.Credential, connectBody); got.status != st.status {
					t.Fatalf("%+v", got)
				}
			}
			if e.snapshot() != before || e.auditRows() != audit || !e.gone(e.node.NodeID) {
				t.Fatal("a typed refusal changed the node, the registry or the audit log")
			}
		})
	}
}

func TestATypedRefusalNeedsTheCredentialItself(t *testing.T) {
	e := newTunnelEnv(t)
	if err := e.s.Revoke(t.Context(), 1, e.node.NodeID); err != nil {
		t.Fatal(err)
	}
	for name, headers := range map[string][]string{
		"an origin":       {"Origin", "https://example.test"},
		"a wrong scheme":  {"Authorization", "Basic " + e.node.Credential},
		"a session":       {"Authorization", "", "Cookie", "__Host-taskto_session=session1"},
		"a short bearer":  {"Authorization", "Bearer " + e.node.Credential[:credentialLength-1]},
		"a long bearer":   {"Authorization", "Bearer " + e.node.Credential + "a"},
		"a lowercase key": {"Authorization", "bearer " + e.node.Credential},
	} {
		if got := e.post("", connectBody, headers...); got.status != http.StatusNotFound || strings.Contains(got.body, "node_") {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if got := e.post(e.node.Credential, connectBody); got.status != 403 {
		t.Fatalf("%+v", got)
	}
}

func TestARefusedNodeNeverTouchesAnotherLiveNode(t *testing.T) {
	e := newTunnelEnv(t)
	sibling := e.granted(1, 3)
	other := e.secondNode()
	mustExec(t, e.s.db, `DELETE FROM node_workspaces WHERE node_id=?`, sibling.NodeID)
	if got := e.post(sibling.Credential, connectBody); got.status != 403 || !strings.Contains(got.body, "node_no_workspaces") {
		t.Fatalf("the sibling without a workspace: %+v", got)
	}
	if err := e.s.Revoke(t.Context(), 1, e.node.NodeID); err != nil {
		t.Fatal(err)
	}
	if got := e.post(e.node.Credential, connectBody); got.status != 403 || !strings.Contains(got.body, "node_revoked") {
		t.Fatalf("the removed node: %+v", got)
	}
	n := e.upHealthy(2, other.NodeID, other.Credential, healthy())
	if err := e.s.Revoke(t.Context(), 2, other.NodeID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the other person's tunnel to close", n.closed)
	if got := e.post(e.node.Credential, connectBody); got.status != 403 || !strings.Contains(got.body, "node_revoked") {
		t.Fatalf("another person's removal changed the answer: %+v", got)
	}
	if got := e.post(other.Credential, connectBody); got.status != 403 || !strings.Contains(got.body, "node_revoked") {
		t.Fatalf("%+v", got)
	}
	live := e.granted(3)
	if got := e.post(live.Credential, connectBody); got.status != http.StatusCreated {
		t.Fatalf("a live node of the same owner: %+v", got)
	}
}

func TestTheTypedAnswerLastsOnlyAsLongAsTheRow(t *testing.T) {
	e := newTunnelEnv(t)
	if err := e.s.Revoke(t.Context(), 1, e.node.NodeID); err != nil {
		t.Fatal(err)
	}
	if got := e.post(e.node.Credential, connectBody); got.status != 403 {
		t.Fatalf("%+v", got)
	}
	mustExec(t, e.s.db, `DELETE FROM nodes`)
	if got := e.post(e.node.Credential, connectBody); got.status != http.StatusNotFound || strings.Contains(got.body, "node_") {
		t.Fatalf("a purged row still answers: %+v", got)
	}
}
