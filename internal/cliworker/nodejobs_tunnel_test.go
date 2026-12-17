//go:build unix

package cliworker_test

import (
	"context"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/nodejobs"
)

func runningJob(t *testing.T, n *nodeAPI) string {
	t.Helper()
	req := jobStart("sleep 60")
	if _, err := n.client.NodeJobStart(context.Background(), nacct(1), req); err != nil {
		t.Fatal(err)
	}
	return req.Job
}

func statusIs(t *testing.T, n *nodeAPI, id string, want nodejobs.Status) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(25 * time.Millisecond) {
		info, err := n.client.NodeJob(context.Background(), nacct(1), id, 0)
		if err != nil {
			t.Fatal(err)
		}
		if info.Status == want {
			return
		}
	}
	t.Fatalf("the job never became %s", want)
}

func TestAServerThatRefusesTheTunnelForNoGrantStopsEveryJobAndLeavesTheNodeUsable(t *testing.T) {
	engine := inProcessEngine(t)
	h := newNode(t, func(m *cliworker.NodeMode, _ *cliworker.Config) { m.Jobs = engine })
	n := newNodeAPI(t, h)
	first, second := runningJob(t, n), runningJob(t, n)
	tunnel := newFakeTunnel(true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = h.w.WatchTunnel(ctx, tunnel) }()
	tunnel.grants <- struct{}{}
	statusIs(t, n, first, nodejobs.Stopped)
	statusIs(t, n, second, nodejobs.Stopped)
	third := runningJob(t, n)
	statusIs(t, n, third, nodejobs.Running)
	if _, err := n.client.NodeJobStop(context.Background(), nacct(1), third); err != nil {
		t.Fatal(err)
	}
}

func TestARevokedNodeStopsItsJobsToo(t *testing.T) {
	engine := inProcessEngine(t)
	h := newNode(t, func(m *cliworker.NodeMode, _ *cliworker.Config) { m.Jobs = engine })
	n := newNodeAPI(t, h)
	id := runningJob(t, n)
	tunnel := newFakeTunnel(true)
	tunnel.stop()
	if err := h.w.WatchTunnel(context.Background(), tunnel); err != nil {
		t.Fatal(err)
	}
	statusIs(t, n, id, nodejobs.Stopped)
}
