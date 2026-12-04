package nodes

import (
	"context"
	"io"
	"net/http"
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
