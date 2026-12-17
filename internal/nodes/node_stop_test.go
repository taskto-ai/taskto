package nodes

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
)

func wantStopped(t *testing.T, l *NodeLink) {
	t.Helper()
	select {
	case <-l.Stopped():
	case <-time.After(10 * time.Second):
		t.Fatal("the node was not told to stop")
	}
}

func wantNotStopped(t *testing.T, l *NodeLink, within time.Duration) {
	t.Helper()
	select {
	case <-l.Stopped():
		t.Fatal("the node was told to stop")
	case <-time.After(within):
	}
}

func TestAStopFrameSettlesRequestsRefusesNewOnesOpensNoTunnelAndKeepsTheNodeUp(t *testing.T) {
	handler, _ := counterHandler()
	r := startNodeRig(t, handler, linkLimits{})
	link := r.nodeLink()
	wantNotStopped(t, link, 50*time.Millisecond)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := link.Request(ctx, 7, []byte("x"))
		result <- err
	}()
	request, ok := r.harness.next(5 * time.Second)
	if !ok || request.kind != frameRequest {
		t.Fatalf("no request: %+v", request)
	}
	r.harness.send(frameStop, stopRevoked, nil)
	wantStopped(t, link)
	if err := <-result; !errors.Is(err, ErrLinkClosed) {
		t.Fatalf("the pending request: %v", err)
	}
	if _, err := link.Request(ctx, 7, nil); !errors.Is(err, ErrLinkClosed) {
		t.Fatalf("a request after the stop: %v", err)
	}
	r.harness.send(frameReply, request.id, []byte{statusOK})
	r.harness.send(frameStop, stopRevoked, nil)
	r.wantRunning()
	select {
	case <-link.Done():
		t.Fatal("the link ended with the stop")
	default:
	}
	r.harness.trySend(frameOpen, 1, nil)
	if err := r.wantEnd(); !errors.Is(err, errLinkFrame) {
		t.Fatalf("an open after the stop: %v", err)
	}
}

func TestAStopFrameClosesTheOpenTunnelAndTheStateGoesDown(t *testing.T) {
	handler, _ := counterHandler()
	r := startNodeRig(t, handler, linkLimits{})
	link := r.nodeLink()
	cc := h2Client(t, r.harness.tunnel(1))
	if status, _ := get(t, cc, "/n"); status != http.StatusOK {
		t.Fatalf("the tunnel did not serve: %d", status)
	}
	r.harness.send(frameStop, stopRevoked, nil)
	wantStopped(t, link)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if up, _ := link.State(); !up {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the tunnel stayed open")
		}
		time.Sleep(5 * time.Millisecond)
	}
	r.wantRunning()
}

func TestAStopFrameThatBreaksTheRulesEndsTheNodesLinkAndStopsNothing(t *testing.T) {
	for name, send := range map[string]func(h *gateHarness){
		"an unknown reason":  func(h *gateHarness) { h.trySend(frameStop, stopRevoked+1, nil) },
		"a number of zero":   func(h *gateHarness) { h.trySend(frameStop, 0, nil) },
		"a payload":          func(h *gateHarness) { h.trySend(frameStop, stopRevoked, []byte{1}) },
		"the largest number": func(h *gateHarness) { h.trySend(frameStop, ^uint32(0), nil) },
	} {
		t.Run(name, func(t *testing.T) {
			handler, _ := counterHandler()
			r := startNodeRig(t, handler, linkLimits{})
			link := r.nodeLink()
			send(r.harness)
			if err := r.wantEnd(); err == nil {
				t.Fatal("the link ended without an error")
			}
			wantNotStopped(t, link, 20*time.Millisecond)
		})
	}
}

func TestTheGateRefusesAStopFrameFromTheNode(t *testing.T) {
	f := newFakeServer(t, false)
	g := startGate(t, func() (gateRecord, recordState) { return gateRecord{}, recordUnpaired }, tunnelIdleLimit, productionTunnelEndpoint())
	g.start()
	writer := &linkWriter{conn: g.node, limit: 5 * time.Second}
	_ = writer.write(frameStop, stopRevoked, nil)
	if err := g.waitEnd(t); !errors.Is(err, errLinkFrame) {
		t.Fatalf("got %v", err)
	}
	if f.attemptCount() != 0 {
		t.Fatal("the gate dialled")
	}
}

type stopRun struct {
	g     *gateRun
	f     *fakeServer
	links chan *NodeLink
}

func startStopRun(t *testing.T, f *fakeServer) *stopRun {
	t.Helper()
	r := &stopRun{f: f, links: make(chan *NodeLink, 1)}
	r.g = startGate(t, always(f.record0()), tunnelIdleLimit, productionTunnelEndpoint())
	go func() {
		_ = serveNodeWithPinHook(r.g.node, func(l *NodeLink) { r.links <- l }, linkLimits{}, nodeWorkerAPI(nil))
	}()
	r.g.start()
	return r
}

func (r *stopRun) link(t *testing.T) *NodeLink {
	t.Helper()
	select {
	case l := <-r.links:
		r.links <- l
		return l
	case <-time.After(10 * time.Second):
		t.Fatal("the node never had a link")
		return nil
	}
}

func TestARevokedFirstDialPinsTheNodeThenStopsIt(t *testing.T) {
	f := newFakeServer(t, false)
	f.connect = func(int) (int, string) { return envelope(http.StatusForbidden, apierr.CodeNodeRevoked) }
	r := startStopRun(t, f)
	link := r.link(t)
	wantStopped(t, link)
	awaitGate(t, "the report", func() bool { return len(r.g.report.all()) == 1 })
	r.g.settled(t)
	if f.attemptCount() != 1 {
		t.Fatalf("the gate dialled %d times", f.attemptCount())
	}
	select {
	case <-link.Done():
		t.Fatal("the node's link ended")
	default:
	}
	r.g.cancel()
	if err := r.g.waitEnd(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

func TestARevokedDialAfterAWorkingTunnelStopsTheNodeToo(t *testing.T) {
	f := newFakeServer(t, false)
	f.mode = "close"
	f.connect = func(attempt int) (int, string) {
		if attempt == 1 {
			return http.StatusCreated, ""
		}
		return envelope(http.StatusForbidden, apierr.CodeNodeRevoked)
	}
	r := startStopRun(t, f)
	link := r.link(t)
	wantStopped(t, link)
	if f.attemptCount() != 2 {
		t.Fatalf("attempts %d", f.attemptCount())
	}
}

func TestOtherRefusalsSendNoStopAndTheGateConnectsByItself(t *testing.T) {
	f := newFakeServer(t, false)
	refusals := []func() (int, string){
		func() (int, string) { return envelope(http.StatusForbidden, apierr.CodeNodesDisabled) },
		func() (int, string) { return envelope(http.StatusForbidden, apierr.CodeNodeNoWorkspaces) },
		func() (int, string) { return http.StatusNotFound, "" },
		func() (int, string) { return envelope(http.StatusForbidden, apierr.CodeBadRequest) },
	}
	f.connect = func(attempt int) (int, string) {
		if attempt <= len(refusals) {
			return refusals[attempt-1]()
		}
		return http.StatusCreated, ""
	}
	r := startStopRun(t, f)
	if result := f.waitProbe(); result.err != nil || result.status != http.StatusOK {
		t.Fatalf("the gate did not connect: %+v", result)
	}
	wantNotStopped(t, r.link(t), 100*time.Millisecond)
}

func TestAProtocolRefusalPutsNothingOnTheLink(t *testing.T) {
	f := newFakeServer(t, false)
	f.connect = func(int) (int, string) { return http.StatusUpgradeRequired, "" }
	g := startGate(t, always(f.record0()), tunnelIdleLimit, productionTunnelEndpoint())
	g.start()
	awaitGate(t, "the report", func() bool { return len(g.report.all()) == 1 })
	_ = g.node.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if n, err := g.node.Read(make([]byte, 16)); n != 0 {
		t.Fatalf("the gate wrote %d bytes to the node: %v", n, err)
	}
}

func TestOnlyTheExactRevokedEnvelopeSendsAStop(t *testing.T) {
	cases := map[string]string{
		"a field named twice":        `{"error":"x","code":"node_revoked","code":"node_revoked"}`,
		"field names in other case":  `{"Error":"x","Code":"node_revoked"}`,
		"no error text":              `{"code":"node_revoked"}`,
		"a field the envelope lacks": `{"error":"x","code":"node_revoked","extra":1}`,
		"text after the object":      `{"error":"x","code":"node_revoked"} {}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFakeServer(t, false)
			f.connect = func(attempt int) (int, string) {
				if attempt == 1 {
					return http.StatusForbidden, body
				}
				return http.StatusCreated, ""
			}
			r := startStopRun(t, f)
			if result := f.waitProbe(); result.err != nil || result.status != http.StatusOK {
				t.Fatalf("the gate did not retry: %+v", result)
			}
			wantNotStopped(t, r.link(t), 50*time.Millisecond)
		})
	}
	t.Run("another media type", func(t *testing.T) {
		f := newFakeServer(t, false)
		f.media = "text/plain"
		f.connect = func(attempt int) (int, string) {
			if attempt == 1 {
				status, body := envelope(http.StatusForbidden, apierr.CodeNodeRevoked)
				return status, body
			}
			return http.StatusCreated, ""
		}
		r := startStopRun(t, f)
		if result := f.waitProbe(); result.err != nil || result.status != http.StatusOK {
			t.Fatalf("the gate did not retry: %+v", result)
		}
		wantNotStopped(t, r.link(t), 50*time.Millisecond)
	})
}

func TestARequestIssuedBeforeTheStopNeverReachesTheWire(t *testing.T) {
	handler, _ := counterHandler()
	r := startNodeRig(t, handler, linkLimits{})
	link := r.nodeLink()
	reached := make(chan struct{})
	release := make(chan struct{})
	issuedPauseForTest = func() {
		close(reached)
		<-release
	}
	defer func() { issuedPauseForTest = nil }()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := link.Request(ctx, 7, []byte("x"))
		result <- err
	}()
	select {
	case <-reached:
	case <-time.After(5 * time.Second):
		t.Fatal("the request was not issued")
	}
	r.harness.send(frameStop, stopRevoked, nil)
	wantStopped(t, link)
	close(release)
	if err := <-result; !errors.Is(err, ErrLinkClosed) {
		t.Fatalf("the settled request: %v", err)
	}
	select {
	case f := <-r.harness.frames:
		t.Fatalf("a settled request reached the gate: %+v", f)
	case <-time.After(300 * time.Millisecond):
	}
	r.wantRunning()
}

func TestTheNodeReportsStoppedOnlyAfterAWriteThatHadBegunIsDone(t *testing.T) {
	handler, _ := counterHandler()
	r := startNodeRig(t, handler, linkLimits{})
	link := r.nodeLink()
	reached := make(chan struct{})
	release := make(chan struct{})
	var once, releaseOnce sync.Once
	letGo := func() { releaseOnce.Do(func() { close(release) }) }
	defer letGo()
	pause := func(kind byte) {
		if kind != frameRequest {
			return
		}
		once.Do(func() {
			close(reached)
			<-release
		})
	}
	writePauseForTest.Store(&pause)
	defer writePauseForTest.Store(nil)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := link.Request(ctx, 7, []byte("x"))
		result <- err
	}()
	select {
	case <-reached:
	case <-time.After(5 * time.Second):
		t.Fatal("the request did not reach its write")
	}
	r.harness.send(frameStop, stopRevoked, nil)
	wantNotStopped(t, link, 300*time.Millisecond)
	letGo()
	wantStopped(t, link)
	if err := <-result; !errors.Is(err, ErrLinkClosed) {
		t.Fatalf("the request: %v", err)
	}
	select {
	case f := <-r.harness.frames:
		if f.kind != frameRequest {
			t.Fatalf("unexpected frame: %+v", f)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the write that had begun did not complete")
	}
	select {
	case f := <-r.harness.frames:
		t.Fatalf("a frame was written after the node stopped: %+v", f)
	case <-time.After(300 * time.Millisecond):
	}
	r.wantRunning()
}
