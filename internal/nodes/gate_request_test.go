package nodes

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func startRequestRig(t *testing.T, ops gateOperations) (*gateRig, net.Conn) {
	t.Helper()
	r := newGateRig(t, time.Hour, linkLimits{})
	r.tunnel.ops = ops
	far := r.offer()
	r.start()
	r.takePin()
	r.wantFrame(frameOpen, 1)
	return r, far
}

func (r *gateRig) ask(id uint32, op byte, body []byte) {
	r.t.Helper()
	r.harness.send(frameRequest, id, append([]byte{op}, body...))
}

func (r *gateRig) wantReply(id uint32, status byte, body string) {
	r.t.Helper()
	f := r.wantFrame(frameReply, id)
	if f.payload[0] != status || string(f.payload[1:]) != body {
		r.t.Fatalf("reply %d: status %d body %q, want status %d body %q", id, f.payload[0], f.payload[1:], status, body)
	}
}

func (r *gateRig) wantNoFrame() {
	r.t.Helper()
	select {
	case f, ok := <-r.harness.frames:
		if ok {
			r.t.Fatalf("an unexpected frame: %+v", f)
		}
	case <-time.After(100 * time.Millisecond):
	}
}

func TestTheProductionTableHasNoOperation(t *testing.T) {
	if n := len(productionGateOperations()); n != 0 {
		t.Fatalf("the table has %d operations", n)
	}
}

func TestEveryOperationByteIsUnsupportedAndTheGateCallsNobody(t *testing.T) {
	r, _ := startRequestRig(t, productionGateOperations())
	dialed := r.dialed.Load()
	for op := 0; op < 256; op++ {
		id := uint32(op + 1)
		r.ask(id, byte(op), []byte("body"))
		r.wantReply(id, statusUnsupported, "")
	}
	r.wantNoFrame()
	if r.dialed.Load() != dialed {
		t.Fatal("the gate made a call for a request")
	}
	r.wantRunning()
}

func TestARequestBeforeThePinEndsTheLinkAndNothingIsWritten(t *testing.T) {
	r := newGateRig(t, time.Hour, linkLimits{})
	r.tunnel.ops = productionGateOperations()
	r.start()
	writer := &linkWriter{conn: r.node, limit: 5 * time.Second}
	if err := writer.write(frameRequest, 1, []byte{1}); err != nil {
		t.Fatal(err)
	}
	if err := r.wantEnd(); !errors.Is(err, errLinkFrame) {
		t.Fatalf("got %v", err)
	}
	_ = r.node.SetReadDeadline(time.Now().Add(time.Second))
	if n, err := r.node.Read(make([]byte, 64)); n != 0 {
		t.Fatalf("%d bytes were written to the node (%v)", n, err)
	}
}

func TestARequestRightAfterThePinIsAnswered(t *testing.T) {
	for range 50 {
		r, _ := startRequestRig(t, productionGateOperations())
		r.ask(1, 7, nil)
		r.wantReply(1, statusUnsupported, "")
	}
}

type heldOperations struct {
	started   chan int
	release   chan struct{}
	cancelled chan struct{}
	calls     atomic.Int32
}

func (h *heldOperations) table() gateOperations {
	return gateOperations{
		1: func(ctx context.Context, body []byte) ([]byte, error) {
			h.calls.Add(1)
			h.started <- len(body)
			select {
			case <-h.release:
				return body, nil
			case <-ctx.Done():
				h.cancelled <- struct{}{}
				return nil, ctx.Err()
			}
		},
	}
}

func newHeld() *heldOperations {
	return &heldOperations{started: make(chan int, 16), release: make(chan struct{}), cancelled: make(chan struct{}, 16)}
}

func TestAtMostFourOperationsRunAndTheFifthIsBusyWhileAnUnknownOneIsStillUnsupported(t *testing.T) {
	held := newHeld()
	r, _ := startRequestRig(t, held.table())
	for id := uint32(1); id <= 4; id++ {
		r.ask(id, 1, bytes.Repeat([]byte("x"), int(id)))
		<-held.started
	}
	r.ask(5, 1, []byte("five"))
	r.wantReply(5, statusBusy, "")
	r.ask(6, 9, nil)
	r.wantReply(6, statusUnsupported, "")
	if held.calls.Load() != 4 {
		t.Fatalf("%d operations ran", held.calls.Load())
	}
	close(held.release)
	seen := map[uint32]bool{}
	for range 4 {
		f := r.wantFrameKind(frameReply)
		if f.payload[0] != statusOK || len(f.payload[1:]) != int(f.id) {
			t.Fatalf("reply %d: %v", f.id, f.payload)
		}
		seen[f.id] = true
	}
	if len(seen) != 4 {
		t.Fatalf("replies for %v", seen)
	}
	r.ask(7, 1, []byte("again"))
	<-held.started
	r.wantReply(7, statusOK, "again")
}

func (r *gateRig) wantFrameKind(kind byte) linkFrame {
	r.t.Helper()
	f, ok := r.harness.next(5 * time.Second)
	if !ok || f.kind != kind {
		r.t.Fatalf("got %+v %v, want kind %d", f, ok, kind)
	}
	return f
}

func TestASlotIsFreeAgainOnceItsReplyIsWritten(t *testing.T) {
	held := newHeld()
	r, _ := startRequestRig(t, held.table())
	for id := uint32(1); id <= 4; id++ {
		r.ask(id, 1, []byte("x"))
		<-held.started
	}
	held.release <- struct{}{}
	r.wantFrameKind(frameReply)
	deadline := time.Now().Add(5 * time.Second)
	for id := uint32(5); ; id++ {
		r.ask(id, 1, []byte("y"))
		select {
		case <-held.started:
			close(held.release)
			return
		case f := <-r.harness.frames:
			if f.kind != frameReply || f.id != id || f.payload[0] != statusBusy {
				t.Fatalf("got %+v", f)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no answer")
		}
		if time.Now().After(deadline) {
			t.Fatal("the slot was never freed")
		}
	}
}

func TestAnIdThatIsInFlightEndsTheLink(t *testing.T) {
	held := newHeld()
	r, _ := startRequestRig(t, held.table())
	r.ask(1, 1, []byte("x"))
	<-held.started
	r.harness.trySend(frameRequest, 1, []byte{1, 'x'})
	if err := r.wantEnd(); !errors.Is(err, errLinkFrame) {
		t.Fatalf("got %v", err)
	}
	if held.calls.Load() != 1 {
		t.Fatalf("%d operations ran", held.calls.Load())
	}
}

func TestAnOperationsErrorCrossesAsFailedWithNoTextAndABigResultIsFailed(t *testing.T) {
	r, _ := startRequestRig(t, gateOperations{
		1: func(context.Context, []byte) ([]byte, error) { return nil, errors.New("the secret reason") },
		2: func(context.Context, []byte) ([]byte, error) {
			return bytes.Repeat([]byte("x"), requestBodyLimit+1), nil
		},
		3: func(context.Context, []byte) ([]byte, error) { return bytes.Repeat([]byte("x"), requestBodyLimit), nil },
		4: func(_ context.Context, body []byte) ([]byte, error) { return body, nil },
	})
	r.ask(1, 1, nil)
	f := r.wantFrame(frameReply, 1)
	if !bytes.Equal(f.payload, []byte{statusFailed}) {
		t.Fatalf("got %v", f.payload)
	}
	r.ask(2, 2, nil)
	f = r.wantFrame(frameReply, 2)
	if !bytes.Equal(f.payload, []byte{statusFailed}) {
		t.Fatalf("an oversized result: %d bytes", len(f.payload))
	}
	r.ask(3, 3, nil)
	if f = r.wantFrame(frameReply, 3); len(f.payload) != linkPayloadLimit || f.payload[0] != statusOK {
		t.Fatalf("the largest result: %d bytes", len(f.payload))
	}
	r.ask(4, 4, bytes.Repeat([]byte("y"), requestBodyLimit))
	if f = r.wantFrame(frameReply, 4); len(f.payload) != linkPayloadLimit {
		t.Fatalf("the largest body: %d bytes", len(f.payload))
	}
}

func TestAHeaderThatDeclaresAnEmptyOrTooBigRequestEndsTheLinkBeforeItsPayloadIsRead(t *testing.T) {
	for name, length := range map[string]uint32{"empty": 0, "too big": linkPayloadLimit + 1} {
		t.Run(name, func(t *testing.T) {
			r, _ := startRequestRig(t, productionGateOperations())
			if _, err := r.node.Write(rawHeader(frameRequest, 1, length)); err != nil {
				t.Fatal(err)
			}
			if err := r.wantEnd(); !errors.Is(err, errLinkFrame) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestAReplyAtTheGateEndsTheLink(t *testing.T) {
	r, _ := startRequestRig(t, productionGateOperations())
	r.harness.trySend(frameReply, 1, []byte{statusOK})
	if err := r.wantEnd(); !errors.Is(err, errLinkFrame) {
		t.Fatalf("got %v", err)
	}
}

func TestOperationsAndTheirRepliesBelongToTheLinkAndNotToATunnel(t *testing.T) {
	held := newHeld()
	r, _ := startRequestRig(t, held.table())
	r.ask(1, 1, []byte("late"))
	<-held.started
	r.cancelTunnel()
	r.ask(2, 9, nil)
	r.wantReply(2, statusUnsupported, "")
	r.offer()
	r.wantFrame(frameOpen, 2)
	r.wantRunning()
	close(held.release)
	r.wantReply(1, statusOK, "late")
}

func (r *gateRig) cancelTunnel() {
	r.t.Helper()
	r.harness.send(frameClose, 1, nil)
}

func TestTheLinkEndingCancelsEveryRunningOperation(t *testing.T) {
	held := newHeld()
	r, _ := startRequestRig(t, held.table())
	r.ask(1, 1, []byte("x"))
	<-held.started
	r.ask(2, 1, []byte("y"))
	<-held.started
	_ = r.node.Close()
	_ = r.wantEnd()
	for range 2 {
		select {
		case <-held.cancelled:
		case <-time.After(5 * time.Second):
			t.Fatal("an operation kept its context after the link ended")
		}
	}
}

func TestBytesThatLookLikeARequestAreOnlyDataBothWays(t *testing.T) {
	var calls atomic.Int32
	r, far := startRequestRig(t, gateOperations{1: func(context.Context, []byte) ([]byte, error) {
		calls.Add(1)
		return nil, nil
	}})
	shaped := append(rawHeader(frameRequest, 1, 2), 1, 'x')
	go func() { _, _ = far.Write(shaped) }()
	if f := r.wantFrame(frameData, 1); !bytes.Equal(f.payload, shaped) {
		t.Fatalf("the server's bytes changed: %v", f.payload)
	}
	r.harness.send(frameData, 1, shaped)
	_ = far.SetReadDeadline(time.Now().Add(5 * time.Second))
	got := make([]byte, len(shaped))
	if _, err := io.ReadFull(far, got); err != nil || !bytes.Equal(got, shaped) {
		t.Fatalf("the node's bytes did not reach the server as they were: %v", err)
	}
	r.wantNoFrame()
	if calls.Load() != 0 {
		t.Fatal("a payload of data ran an operation")
	}
}

func TestTheRealNodeLinkIsRefusedEveryOperationByTheRealGateAndNothingLeavesIt(t *testing.T) {
	r := newGateRig(t, time.Hour, linkLimits{})
	r.tunnel.ops = productionGateOperations()
	r.offer()
	r.start()
	_ = r.node.SetReadDeadline(time.Now().Add(5 * time.Second))
	if account, err := readPinFrame(r.node, pinCompleteWithin); err != nil || account != testAccount {
		t.Fatalf("the pin: %+v %v", account, err)
	}
	_ = r.node.SetReadDeadline(time.Time{})
	links := make(chan *NodeLink, 1)
	go func() {
		_ = serveNodeTunnels(r.ctx, r.node, idleHandler(), func(l *NodeLink) { links <- l }, linkLimits{})
	}()
	link := <-links
	dialed := r.dialed.Load()
	for _, op := range []byte{0, 1, 2, 127, 255} {
		if _, err := link.Request(t.Context(), op, []byte("body")); !errors.Is(err, ErrRequestUnsupported) {
			t.Fatalf("operation %d: %v", op, err)
		}
	}
	if r.dialed.Load() != dialed {
		t.Fatal("the gate made a call for a request")
	}
	r.wantRunning()
}

func newUnitGateLink(t *testing.T, ops gateOperations) (*gateLink, net.Conn) {
	t.Helper()
	peer, node := net.Pipe()
	t.Cleanup(func() { _ = peer.Close(); _ = node.Close() })
	link := newGateLink(peer, time.Hour, linkLimits{})
	link.ops = ops
	return link, node
}

func requestFrame(id uint32, op byte, body string) linkFrame {
	return linkFrame{kind: frameRequest, id: id, payload: append([]byte{op}, body...)}
}

func TestAFailedPinAdmitsNoRequest(t *testing.T) {
	var calls atomic.Int32
	link, node := newUnitGateLink(t, gateOperations{1: func(context.Context, []byte) ([]byte, error) { calls.Add(1); return nil, nil }})
	_ = node.Close()
	if err := link.sendPin(testAccount); err == nil {
		t.Fatal("the pin was written to a closed link")
	}
	if err := link.request(t.Context(), requestFrame(1, 1, "x")); !errors.Is(err, errLinkFrame) {
		t.Fatalf("got %v", err)
	}
	if calls.Load() != 0 {
		t.Fatal("an operation ran after a failed pin")
	}
}

func TestARequestReceivedWhileThePinIsBeingWrittenWaitsForTheWriteAndThenRuns(t *testing.T) {
	var calls atomic.Int32
	link, node := newUnitGateLink(t, gateOperations{1: func(context.Context, []byte) ([]byte, error) { calls.Add(1); return nil, nil }})
	go func() { _ = link.sendPin(testAccount) }()
	for link.writer.mu.TryLock() {
		link.writer.mu.Unlock()
		time.Sleep(time.Millisecond)
	}
	result := make(chan error, 1)
	go func() { result <- link.request(t.Context(), requestFrame(1, 1, "x")) }()
	select {
	case err := <-result:
		t.Fatalf("the request was decided before the pin was written: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	go func() { _, _ = io.Copy(io.Discard, node) }()
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the request was never decided")
	}
}

func TestALiveDuplicateEndsTheLinkBeforeAnyReply(t *testing.T) {
	for name, frame := range map[string]linkFrame{
		"an unknown operation": requestFrame(1, 9, ""),
		"a known operation":    requestFrame(1, 1, "x"),
	} {
		t.Run(name, func(t *testing.T) {
			held := newHeld()
			link, node := newUnitGateLink(t, held.table())
			link.writer.pinned = true
			for id := uint32(1); id <= requestSlots; id++ {
				if err := link.request(t.Context(), requestFrame(id, 1, "x")); err != nil {
					t.Fatal(err)
				}
				<-held.started
			}
			got := make(chan int, 1)
			go func() { n, _ := io.Copy(io.Discard, node); got <- int(n) }()
			if err := link.request(t.Context(), frame); !errors.Is(err, errLinkFrame) {
				t.Fatalf("got %v", err)
			}
			_ = link.writer.conn.Close()
			if n := <-got; n != 0 {
				t.Fatalf("%d bytes were written", n)
			}
			close(held.release)
		})
	}
}

func TestASlotIsHeldUntilItsReplyIsWritten(t *testing.T) {
	link, node := newUnitGateLink(t, gateOperations{1: func(context.Context, []byte) ([]byte, error) { return []byte("done"), nil }})
	link.writer.pinned = true
	if err := link.request(t.Context(), requestFrame(1, 1, "x")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	link.mu.Lock()
	held := len(link.inflight)
	link.mu.Unlock()
	if held != 1 {
		t.Fatalf("%d slots are held while the reply is still being written", held)
	}
	go func() { _, _ = io.Copy(io.Discard, node) }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		link.mu.Lock()
		held = len(link.inflight)
		link.mu.Unlock()
		if held == 0 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("the slot was never freed")
}

func TestARequestAfterTheLinkContextEndedRunsNothing(t *testing.T) {
	var calls atomic.Int32
	link, _ := newUnitGateLink(t, gateOperations{1: func(context.Context, []byte) ([]byte, error) { calls.Add(1); return nil, nil }})
	link.writer.pinned = true
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := link.request(ctx, requestFrame(1, 1, "x")); err == nil {
		t.Fatal("a request was admitted after the link ended")
	}
	if calls.Load() != 0 {
		t.Fatal("an operation ran")
	}
}

func TestARequestBeforeThePinClosesTheWritePathSoALateDialSendsNoPin(t *testing.T) {
	r := newGateRig(t, time.Hour, linkLimits{})
	r.tunnel.ops = productionGateOperations()
	release := make(chan struct{})
	near, far := net.Pipe()
	t.Cleanup(func() { _ = near.Close(); _ = far.Close() })
	r.tunnel.dial = func(context.Context, gateRecord) (net.Conn, error) {
		<-release
		return near, nil
	}
	r.start()
	writer := &linkWriter{conn: r.node, limit: 5 * time.Second}
	if err := writer.write(frameRequest, 1, []byte{1}); err != nil {
		t.Fatal(err)
	}
	_ = r.node.SetWriteDeadline(time.Now().Add(5 * time.Second))
	for {
		if _, err := r.node.Write([]byte{0}); err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatal("the gate kept its end of the link open after a request before the pin")
			}
			break
		}
	}
	_ = r.node.SetWriteDeadline(time.Time{})
	close(release)
	if err := r.wantEnd(); err == nil {
		t.Fatal("no error")
	}
	_ = r.node.SetReadDeadline(time.Now().Add(time.Second))
	if n, _ := r.node.Read(make([]byte, 64)); n != 0 {
		t.Fatalf("%d bytes were written to the node after the violation", n)
	}
}

func TestALiveDuplicateEndsTheLinkEvenWhileItsOriginalReplyHoldsTheWriter(t *testing.T) {
	link, node := newUnitGateLink(t, gateOperations{1: func(context.Context, []byte) ([]byte, error) { return []byte("done"), nil }})
	link.writer.pinned = true
	if err := link.request(t.Context(), requestFrame(1, 1, "x")); err != nil {
		t.Fatal(err)
	}
	for !inFlight(link, 1) || !writerIsHeld(link.writer) {
		time.Sleep(time.Millisecond)
	}
	result := make(chan error, 1)
	go func() { result <- link.request(t.Context(), requestFrame(1, 1, "x")) }()
	select {
	case err := <-result:
		if !errors.Is(err, errLinkFrame) {
			t.Fatalf("got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the duplicate waited behind its original's reply")
	}
	_ = node.Close()
}

func TestARequestWaitingForTheWriterWhenTheLinkIsCancelledRunsNothing(t *testing.T) {
	var calls atomic.Int32
	link, _ := newUnitGateLink(t, gateOperations{1: func(context.Context, []byte) ([]byte, error) { calls.Add(1); return nil, nil }})
	link.writer.pinned = true
	ctx, cancel := context.WithCancel(t.Context())
	link.writer.mu.Lock()
	result := make(chan error, 1)
	go func() { result <- link.request(ctx, requestFrame(1, 1, "x")) }()
	time.Sleep(100 * time.Millisecond)
	cancel()
	link.writer.mu.Unlock()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("a request was admitted after the link was cancelled")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the request was never decided")
	}
	time.Sleep(50 * time.Millisecond)
	if calls.Load() != 0 {
		t.Fatal("an operation ran after the link was cancelled")
	}
}

type slowCloseConn struct {
	net.Conn
	closing chan struct{}
	proceed chan struct{}
	writes  atomic.Int32
	once    sync.Once
}

func (c *slowCloseConn) Write(p []byte) (int, error) {
	c.writes.Add(1)
	return c.Conn.Write(p)
}

func (c *slowCloseConn) Close() error {
	c.once.Do(func() { close(c.closing) })
	<-c.proceed
	return c.Conn.Close()
}

func TestADialThatCompletesAsTheReaderRejectsARequestSendsNoPin(t *testing.T) {
	r := newGateRig(t, time.Hour, linkLimits{})
	r.tunnel.ops = productionGateOperations()
	release := make(chan struct{})
	near, far := net.Pipe()
	t.Cleanup(func() { _ = near.Close(); _ = far.Close() })
	r.tunnel.dial = func(context.Context, gateRecord) (net.Conn, error) {
		<-release
		return near, nil
	}
	peer := &slowCloseConn{Conn: r.peer, closing: make(chan struct{}), proceed: make(chan struct{})}
	go func() { r.ended <- r.tunnel.run(r.ctx, peer) }()
	writer := &linkWriter{conn: r.node, limit: 5 * time.Second}
	if err := writer.write(frameRequest, 1, []byte{1}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-peer.closing:
	case <-time.After(5 * time.Second):
		t.Fatal("the reader did not reject the request")
	}
	close(release)
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) && peer.writes.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	if n := peer.writes.Load(); n != 0 {
		t.Fatalf("%d writes reached the link after the request was rejected", n)
	}
	close(peer.proceed)
	if err := r.wantEnd(); err == nil {
		t.Fatal("no error")
	}
}

func writerIsHeld(w *linkWriter) bool {
	if w.mu.TryLock() {
		w.mu.Unlock()
		return false
	}
	return true
}

func inFlight(g *gateLink, id uint32) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	_, running := g.inflight[id]
	return running
}

func TestTheRejectionOfARequestBeforeThePinRefusesThePinAtOnce(t *testing.T) {
	link, node := newUnitGateLink(t, productionGateOperations())
	written := make(chan int, 1)
	go func() { n, _ := io.Copy(io.Discard, node); written <- int(n) }()
	if err := link.request(t.Context(), requestFrame(1, 1, "x")); !errors.Is(err, errLinkFrame) {
		t.Fatalf("got %v", err)
	}
	if err := link.sendPin(testAccount); err == nil {
		t.Fatal("the pin was sent after the request was rejected")
	}
	_ = link.writer.conn.Close()
	if n := <-written; n != 0 {
		t.Fatalf("%d bytes were written after the rejection", n)
	}
}
