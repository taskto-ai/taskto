package nodes

import (
	"net/http"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
)

func TestANoGrantFrameTellsTheNodeWithoutHaltingItOrClosingItsTunnel(t *testing.T) {
	handler, _ := counterHandler()
	r := startNodeRig(t, handler, linkLimits{})
	link := r.nodeLink()
	cc := h2Client(t, r.harness.tunnel(1))
	if status, _ := get(t, cc, "/n"); status != http.StatusOK {
		t.Fatalf("the tunnel did not serve: %d", status)
	}
	r.harness.send(frameStop, stopNoGrant, nil)
	select {
	case <-link.NoGrant():
	case <-time.After(5 * time.Second):
		t.Fatal("the node was not told")
	}
	wantNotStopped(t, link, 50*time.Millisecond)
	if up, _ := link.State(); !up {
		t.Fatal("the tunnel went down")
	}
	if status, _ := get(t, cc, "/n"); status != http.StatusOK {
		t.Fatalf("the tunnel stopped serving: %d", status)
	}
	r.wantRunning()
}

func TestAGateTellsTheNodeOnceWhenTheServerRefusesItsTunnelForNoGrant(t *testing.T) {
	f := newFakeServer(t, false)
	refusals := 3
	f.connect = func(attempt int) (int, string) {
		if attempt <= refusals {
			return envelope(http.StatusForbidden, apierr.CodeNodeNoWorkspaces)
		}
		return http.StatusCreated, ""
	}
	g := startGate(t, always(f.record0()), tunnelIdleLimit, productionTunnelEndpoint())
	var mu sync.Mutex
	told := 0
	hooked := make(chan struct{})
	go func() {
		_ = serveNodeWithPinHook(g.node, func(l *NodeLink) {
			close(hooked)
			for {
				select {
				case <-l.NoGrant():
					mu.Lock()
					told++
					mu.Unlock()
				case <-l.Done():
					return
				}
			}
		}, linkLimits{}, nodeWorkerAPI(nil))
	}()
	g.start()
	if result := f.waitProbe(); result.err != nil || result.status != http.StatusOK {
		t.Fatalf("the gate did not connect afterwards: %+v %v", result, result.err)
	}
	<-hooked
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if told != 1 {
		t.Fatalf("the node was told %d times over %d refusals", told, refusals)
	}
}
