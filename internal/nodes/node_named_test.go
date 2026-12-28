package nodes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestOnlyOnePlainNumberNamesTheComputer(t *testing.T) {
	for given, want := range map[string]int64{
		"12": 12, "9223372036854775807": 9223372036854775807,
		"": 0, "0": 0, "-1": 0, "+1": 0, "012": 0, "1 2": 0, "1.0": 0, "x": 0, "9223372036854775808": 0,
	} {
		if got := namedNode(http.Header{nodeHeader: {given}}); got != want {
			t.Errorf("%q: %d, want %d", given, got, want)
		}
	}
	if namedNode(http.Header{}) != 0 || namedNode(http.Header{nodeHeader: {"1", "1"}}) != 0 {
		t.Error("a missing or repeated header named a computer")
	}
}

func TestTheConnectReplyNamesTheComputerThatConnected(t *testing.T) {
	e := newTunnelEnv(t)
	record := gateRecord{credential: e.node.Credential, server: e.srv.URL, account: testAccount}
	ticket, node, err := registerTunnel(t.Context(), pairLoopbackClient, record)
	if err != nil || len(ticket) != tunnelTicketLength || node != e.node.NodeID {
		t.Fatalf("%q %d %v, want computer %d", ticket, node, err, e.node.NodeID)
	}
}

func TestARefusedConnectNamesNoComputer(t *testing.T) {
	e := newTunnelEnv(t)
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, e.srv.URL+"/node/connect", strings.NewReader(connectBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testCredential())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound || len(resp.Header.Values(nodeHeader)) != 0 {
		t.Fatalf("%d %v", resp.StatusCode, resp.Header)
	}
}

func TestAServerThatNamesTheComputerOrNotIsConnectedToAlike(t *testing.T) {
	ticket := strings.Repeat("a", tunnelTicketLength)
	for _, node := range []int64{0, 12} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if node > 0 {
				w.Header().Set(nodeHeader, strconv.FormatInt(node, 10))
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"ticket":"` + ticket + `"}`))
		}))
		got, named, err := registerTunnel(t.Context(), pairLoopbackClient, gateRecord{credential: testCredential(), server: server.URL, account: testAccount})
		server.Close()
		if err != nil || got != ticket || named != node {
			t.Errorf("%d: %q %d %v", node, got, named, err)
		}
	}
}

func TestTheStatusKeepsTheComputerOfTheServerItNames(t *testing.T) {
	var last GateStatus
	keeper := newGateStatusKeeper(func(s GateStatus) error { last = s; return nil }, func(string) {}, time.Now)
	for _, step := range []struct {
		do   func()
		want int64
	}{
		{func() { keeper.note("https://a.example", TunnelConnecting) }, 0},
		{func() { keeper.connected("https://a.example", 12) }, 12},
		{func() { keeper.note("https://a.example", TunnelRetrying) }, 12},
		{func() { keeper.connected("https://a.example", 0) }, 0},
		{func() { keeper.connected("https://a.example", 12) }, 12},
		{func() { keeper.note("", TunnelUnpaired) }, 0},
	} {
		if step.do(); last.Node != step.want {
			t.Fatalf("%+v, want computer %d", last, step.want)
		}
	}
	var none *gateStatusKeeper
	none.connected("https://a.example", 12)
}
