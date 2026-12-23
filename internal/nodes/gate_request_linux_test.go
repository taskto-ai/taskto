package nodes

import (
	"bytes"
	"context"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func TestTheProductionGateTunnelRunsOnlyTheTwoRelayOperationsAndNothingLeavesItForAnyOtherByte(t *testing.T) {
	tunnel := productionGateTunnel(gateMetadata{})
	if len(tunnel.ops) != 0 || tunnel.relay == nil {
		t.Fatalf("the production tunnel has %d operations and a relay of %v", len(tunnel.ops), tunnel.relay)
	}
	record := gateRecord{credential: testCredential(), server: "https://taskto.example", account: testAccount}
	near, far := net.Pipe()
	var dials atomic.Int32
	tunnel.load = always(record)
	tunnel.dial = func(context.Context, gateRecord) (net.Conn, error) { dials.Add(1); return near, nil }
	tunnel.sleep = func(ctx context.Context, _ time.Duration) { <-ctx.Done() }
	tunnel.report = func(string) {}
	peer, node := net.Pipe()
	requests, requestWrite := io.Pipe()
	t.Cleanup(func() { _ = near.Close(); _ = far.Close(); _ = node.Close(); _ = requestWrite.Close() })
	go func() { _ = serveGate(peer, requests, discardCloser{}, nil, tunnel) }()
	_ = node.SetReadDeadline(time.Now().Add(5 * time.Second))
	if account, _, err := readPinFrame(node, pinCompleteWithin); err != nil || account != testAccount {
		t.Fatalf("the pin: %+v %v", account, err)
	}
	_ = node.SetReadDeadline(time.Time{})
	h := newGateHarness(t, node)
	if f, ok := h.next(5 * time.Second); !ok || f.kind != frameOpen {
		t.Fatalf("got %+v %v", f, ok)
	}
	atServer := make(chan []byte, 1)
	go func() {
		got, _ := io.ReadAll(far)
		atServer <- got
	}()
	body := []byte("a recognizable body")
	for op := 0; op < 256; op++ {
		id := uint32(op + 1)
		h.send(frameRequest, id, append([]byte{byte(op)}, body...))
		f, ok := h.next(5 * time.Second)
		want := statusUnsupported
		if byte(op) == relayOpMCP || byte(op) == relayOpApproval {
			want = statusFailed
		}
		if !ok || f.kind != frameReply || f.id != id || !bytes.Equal(f.payload, []byte{want}) {
			t.Fatalf("operation %d: %+v %v", op, f, ok)
		}
	}
	select {
	case f := <-h.frames:
		t.Fatalf("an extra frame: %+v", f)
	case <-time.After(100 * time.Millisecond):
	}
	_ = far.Close()
	select {
	case got := <-atServer:
		if len(got) != 0 {
			t.Fatalf("%d bytes reached the server's end of the tunnel", len(got))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the server's end did not finish")
	}
	if dials.Load() != 1 {
		t.Fatalf("the gate dialled %d times", dials.Load())
	}
}
