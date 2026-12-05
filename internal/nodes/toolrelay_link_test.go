package nodes

import (
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

type gateStub struct {
	mu    sync.Mutex
	calls []relayCall
	reply func(relayCall) (int, []byte)
}

func (g *gateStub) seen() []relayCall {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]relayCall(nil), g.calls...)
}

func serveRelayGate(t *testing.T, r *nodeRig, reply func(relayCall) (int, []byte)) *gateStub {
	t.Helper()
	g := &gateStub{reply: reply}
	go func() {
		for {
			f, ok := r.harness.next(time.Minute)
			if !ok {
				return
			}
			if f.kind != frameRequest || f.payload[0] != relayOpMCP {
				continue
			}
			call, ok := decodeMCPBody(f.payload[1:])
			if !ok {
				r.harness.trySend(frameReply, f.id, []byte{statusFailed})
				continue
			}
			g.mu.Lock()
			g.calls = append(g.calls, call)
			g.mu.Unlock()
			status, body := g.reply(call)
			r.harness.trySend(frameReply, f.id, append([]byte{statusOK}, encodeRelayReply(status, body)...))
		}
	}()
	return g
}

func TestACallTravelsThroughTheRealLinkAsOneRequestWithTheServersTokenAndTheAnswerComesBack(t *testing.T) {
	rig := startNodeRig(t, idleHandler(), linkLimits{})
	gate := serveRelayGate(t, rig, func(relayCall) (int, []byte) {
		return http.StatusOK, []byte(`{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"done"}]}}`)
	})
	relay, err := NewToolRelay()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = relay.Close() })
	relay.Use(rig.nodeLink())
	tools, _, err := relay.Register("c7-1", relayServerToken)
	if err != nil {
		t.Fatal(err)
	}
	status, body, _ := relayRequest{url: tools.URL, headers: jsonHeaders(tools.Token), body: relayMessage}.do(t)
	if status != 200 || !strings.Contains(body, `"done"`) {
		t.Fatalf("got %d %q", status, body)
	}
	calls := gate.seen()
	if len(calls) != 1 || calls[0].token != relayServerToken || calls[0].approval != "" || string(calls[0].message) != relayMessage {
		t.Fatalf("the gate saw %+v", calls)
	}
}

func TestAMessageAtTheLimitCrossesAndOneByteMoreWritesNoFrame(t *testing.T) {
	rig := startNodeRig(t, idleHandler(), linkLimits{})
	gate := serveRelayGate(t, rig, func(relayCall) (int, []byte) { return http.StatusOK, []byte(`{}`) })
	relay, err := NewToolRelay()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = relay.Close() })
	relay.Use(rig.nodeLink())
	tools, _, _ := relay.Register("c7-1", relayServerToken)
	room := requestBodyLimit - 2 - len(relayServerToken) - 1
	pad := func(n int) string {
		prefix, suffix := `{"a":"`, `"}`
		return prefix + strings.Repeat("x", n-len(prefix)-len(suffix)) + suffix
	}
	if status, _, _ := (relayRequest{url: tools.URL, headers: jsonHeaders(tools.Token), body: pad(room)}).do(t); status != 200 {
		t.Fatalf("a message of %d bytes: %d", room, status)
	}
	if status, _, _ := (relayRequest{url: tools.URL, headers: jsonHeaders(tools.Token), body: pad(room + 1)}).do(t); status != http.StatusRequestEntityTooLarge {
		t.Fatalf("one byte more: %d", status)
	}
	if n := len(gate.seen()); n != 1 {
		t.Fatalf("the gate saw %d calls", n)
	}
}

func TestACallWaitingForTheLinksWriterWritesNoFrameOnceItsRegistrationEnds(t *testing.T) {
	rig := startNodeRig(t, idleHandler(), linkLimits{})
	gate := serveRelayGate(t, rig, func(relayCall) (int, []byte) { return http.StatusOK, []byte(`{}`) })
	relay, err := NewToolRelay()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = relay.Close() })
	link := rig.nodeLink()
	relay.Use(link)
	tools, release, _ := relay.Register("c7-1", relayServerToken)
	link.writer.mu.Lock()
	unlocked := false
	unlock := func() {
		if !unlocked {
			unlocked = true
			link.writer.mu.Unlock()
		}
	}
	defer unlock()
	done := make(chan int, 1)
	go func() {
		status, _, _ := relayRequest{url: tools.URL, headers: jsonHeaders(tools.Token), body: relayMessage}.do(t)
		done <- status
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		link.mu.Lock()
		waiting := len(link.pending)
		link.mu.Unlock()
		if waiting == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the call never reached the writer")
		}
		time.Sleep(5 * time.Millisecond)
	}
	release()
	unlock()
	if status := <-done; status != http.StatusBadGateway {
		t.Fatalf("the call's answer: %d", status)
	}
	time.Sleep(300 * time.Millisecond)
	if calls := gate.seen(); len(calls) != 0 {
		t.Fatalf("the gate received %d calls after the release", len(calls))
	}
	link.mu.Lock()
	pending, issued := len(link.pending), link.issued
	link.mu.Unlock()
	if pending != 0 || issued != 0 {
		t.Fatalf("the refused call left %d pending and used %d numbers", pending, issued)
	}
}

func TestACallWhoseStartMarkerWaitsForTheLinkWritesNoFrameOnceItsRegistrationEnds(t *testing.T) {
	rig := startNodeRig(t, idleHandler(), linkLimits{})
	gate := serveRelayGate(t, rig, func(relayCall) (int, []byte) { return http.StatusOK, []byte(`{}`) })
	relay, err := NewToolRelay()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = relay.Close() })
	link := rig.nodeLink()
	relay.Use(link)
	tools, release, _ := relay.Register("c7-1", relayServerToken)
	held := make(chan struct{})
	issuedPauseForTest = func() {
		link.mu.Lock()
		close(held)
	}
	defer func() { issuedPauseForTest = nil }()
	done := make(chan int, 1)
	go func() {
		status, _, _ := relayRequest{url: tools.URL, headers: jsonHeaders(tools.Token), body: relayMessage}.do(t)
		done <- status
	}()
	select {
	case <-held:
	case <-time.After(10 * time.Second):
		t.Fatal("the call never reached the writer")
	}
	time.Sleep(200 * time.Millisecond)
	release()
	link.mu.Unlock()
	if status := <-done; status != http.StatusBadGateway {
		t.Fatalf("the call's answer: %d", status)
	}
	time.Sleep(300 * time.Millisecond)
	if calls := gate.seen(); len(calls) != 0 {
		t.Fatalf("the gate received %d calls after the release", len(calls))
	}
}
