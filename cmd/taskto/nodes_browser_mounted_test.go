package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/config"
)

type browserLocationReply struct {
	Location struct {
		Kind   string `json:"kind"`
		NodeID int64  `json:"node_id"`
		Online bool   `json:"online"`
	} `json:"location"`
}

func mountedBrowserConfig(t *testing.T, computers bool) config.Config {
	t.Helper()
	cfg := mountedConfig(t, t.TempDir(), computers)
	cfg.Browser, cfg.CLIWorkers, cfg.UnsafePrivilegedAgents = true, "local", privilegedTestMachine(t)
	return cfg
}

func TestTheServerGivesTheBrowserTheComputersWhenTheyAreOn(t *testing.T) {
	logs := captureLog(t)
	addr, _ := runMounted(t, mountedBrowserConfig(t, true))
	c := newMountedClient(t, addr)
	token := setupTokenLine.FindStringSubmatch(logs.String())
	if token == nil {
		t.Fatal("no setup token")
	}
	me := signUp(t, c, token[1])
	p := pairOnServer(t, c, me.workspace)
	tunnel := joinTunnel(t, addr, p, connectTicket(t, c, p))
	select {
	case <-tunnel.probed:
	case <-time.After(10 * time.Second):
		t.Fatal("the server never probed the node")
	}
	c.expect(http.StatusOK, http.MethodPut, "/api/me/browser/location", map[string]any{"node_id": p.node, "password": mountedPassword})
	var got browserLocationReply
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		got = browserLocationReply{}
		if err := json.Unmarshal(c.expect(http.StatusOK, http.MethodGet, "/api/me/browser", nil), &got); err != nil {
			t.Fatal(err)
		}
		if got.Location.Online || time.Now().After(deadline) {
			break
		}
	}
	if got.Location.Kind != "computer" || got.Location.NodeID != p.node || !got.Location.Online {
		t.Fatalf("the status says %+v", got.Location)
	}
	status, body := c.do(http.MethodPost, "/api/me/browser/start", map[string]string{"browser": "personal"})
	want := fmt.Sprintf("POST /browser/users/%d/start ", me.user)
	deadline := time.After(10 * time.Second)
	for {
		select {
		case line := <-tunnel.probed:
			if strings.HasPrefix(line, want) && len(strings.Fields(line)) == 3 {
				return
			}
		case <-deadline:
			t.Fatalf("the start never reached the computer (status %d: %s)", status, body)
		}
	}
}

func TestTheServerWithComputersOffKeepsTheBrowserOnTheServer(t *testing.T) {
	logs := captureLog(t)
	addr, _ := runMounted(t, mountedBrowserConfig(t, false))
	c := newMountedClient(t, addr)
	token := setupTokenLine.FindStringSubmatch(logs.String())
	if token == nil {
		t.Fatal("no setup token")
	}
	signUp(t, c, token[1])
	c.expect(http.StatusNotFound, http.MethodPut, "/api/me/browser/location", map[string]any{"node_id": nil})
	var got browserLocationReply
	if err := json.Unmarshal(c.expect(http.StatusOK, http.MethodGet, "/api/me/browser", nil), &got); err != nil {
		t.Fatal(err)
	}
	if got.Location.Kind == "computer" {
		t.Fatalf("the status says %+v", got.Location)
	}
}
