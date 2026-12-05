package nodes

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

func TestTheGatesDialReachesTheServersTunnelAndTheServerGetsTheNodesHealth(t *testing.T) {
	e := newTunnelEnv(t)
	id := e.node.NodeID
	record := gateRecord{credential: e.node.Credential, server: e.srv.URL, account: cliowner.Account{User: e.node.UserID, Identity: e.node.Identity}}
	g := startGate(t, always(record), tunnelIdleLimit, productionTunnelEndpoint())
	g.serveNode()
	g.start()
	eventually(t, "the server to reach the node through the gate", func() bool { return e.s.Client(1, id) != nil })

	cc := e.s.Client(1, id)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://node/health", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := cc.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, tunnelHealthLimit))
	if err != nil || resp.StatusCode != http.StatusOK || !parseHealth(body) {
		t.Fatalf("the node's health through the tunnel: %d %s %v", resp.StatusCode, body, err)
	}
	if got := e.lastAddress(id); got == nil || *got != "127.0.0.1" {
		t.Fatalf("last address: %v", got)
	}
	if e.s.Client(2, id) != nil {
		t.Fatal("another person reached the tunnel")
	}
}

func (e *tunnelEnv) gateRecord() gateRecord {
	return gateRecord{credential: e.node.Credential, server: e.srv.URL, account: cliowner.Account{User: e.node.UserID, Identity: e.node.Identity}}
}

func TestAComputerWithNoWorkspaceKeepsDialingUntilAGrantAndThenConnectsOnTheSameGate(t *testing.T) {
	e := newTunnelEnv(t)
	id := e.node.NodeID
	mustExec(t, e.s.db, `DELETE FROM node_workspaces WHERE node_id=?`, id)
	g := startGate(t, always(e.gateRecord()), tunnelIdleLimit, productionTunnelEndpoint())
	g.serveNode()
	g.start()
	awaitGate(t, "the gate to be told", func() bool { return len(g.report.all()) == 1 && len(g.sleeps.durations()) >= 3 })
	if e.s.Client(1, id) != nil || !strings.Contains(g.report.all()[0], "no workspace") {
		t.Fatalf("reports %q", g.report.all())
	}
	mustExec(t, e.s.db, `INSERT INTO node_workspaces(node_id,user_id,workspace_id) VALUES(?,?,1)`, id, 1)
	eventually(t, "the same gate to connect once a workspace is granted", func() bool { return e.s.Client(1, id) != nil })
	if len(g.report.all()) != 1 {
		t.Fatalf("reports %q", g.report.all())
	}
}

func TestADisabledAccountIsToldAndTheSameGateConnectsWhenItIsEnabledAgain(t *testing.T) {
	e := newTunnelEnv(t)
	id := e.node.NodeID
	mustExec(t, e.s.db, `UPDATE users SET disabled_at='2026-01-01T00:00:00Z' WHERE id=1`)
	g := startGate(t, always(e.gateRecord()), tunnelIdleLimit, productionTunnelEndpoint())
	g.serveNode()
	g.start()
	awaitGate(t, "the gate to be told", func() bool { return len(g.report.all()) == 1 && len(g.sleeps.durations()) >= 3 })
	if !strings.Contains(g.report.all()[0], "disabled") {
		t.Fatalf("reports %q", g.report.all())
	}
	mustExec(t, e.s.db, `UPDATE users SET disabled_at=NULL WHERE id=1`)
	eventually(t, "the same gate to connect", func() bool { return e.s.Client(1, id) != nil })
}

func TestARemovedComputerEndsItsTunnelAndTheRealGateStopsAtTheServersAnswer(t *testing.T) {
	e := newTunnelEnv(t)
	id := e.node.NodeID
	g := startGate(t, always(e.gateRecord()), tunnelIdleLimit, productionTunnelEndpoint())
	g.serveNode()
	g.start()
	eventually(t, "the tunnel", func() bool { return e.s.Client(1, id) != nil })
	if err := e.s.Revoke(t.Context(), 1, id); err != nil {
		t.Fatal(err)
	}
	awaitGate(t, "the gate to be told", func() bool { return len(g.report.all()) == 1 })
	waits := len(g.sleeps.durations())
	time.Sleep(300 * time.Millisecond)
	if len(g.report.all()) != 1 || len(g.sleeps.durations()) != waits || !strings.Contains(g.report.all()[0], "removed") || e.s.Client(1, id) != nil {
		t.Fatalf("reports %q, waits %d then %d", g.report.all(), waits, len(g.sleeps.durations()))
	}
}
