package nodes

import (
	"bytes"
	"context"
	"errors"
	"math"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

type askResult struct {
	body []byte
	err  error
}

func (r *nodeRig) ask(ctx context.Context, op byte, body []byte) chan askResult {
	r.t.Helper()
	link := r.nodeLink()
	out := make(chan askResult, 1)
	go func() {
		b, err := link.Request(ctx, op, body)
		out <- askResult{b, err}
	}()
	return out
}

func (r *nodeRig) wantRequest(id uint32, op byte, body string) {
	r.t.Helper()
	f, ok := r.harness.next(5 * time.Second)
	if !ok || f.kind != frameRequest || f.id != id || f.payload[0] != op || string(f.payload[1:]) != body {
		r.t.Fatalf("got %+v %v, want request %d op %d body %q", f, ok, id, op, body)
	}
}

func (r *nodeRig) answer(id uint32, status byte, body string) {
	r.t.Helper()
	r.harness.send(frameReply, id, append([]byte{status}, body...))
}

func wantResult(t *testing.T, out chan askResult) askResult {
	t.Helper()
	select {
	case res := <-out:
		return res
	case <-time.After(5 * time.Second):
		t.Fatal("the request did not finish")
		return askResult{}
	}
}

func wantWaiting(t *testing.T, out chan askResult) {
	t.Helper()
	select {
	case res := <-out:
		t.Fatalf("the request finished: %+v", res)
	case <-time.After(100 * time.Millisecond):
	}
}

func idleHandler() http.Handler { return http.NewServeMux() }

func TestARequestCarriesItsOperationAndBodyAndTheReplyComesBack(t *testing.T) {
	r := startNodeRig(t, idleHandler(), linkLimits{})
	out := r.ask(t.Context(), 7, []byte("hello"))
	r.wantRequest(1, 7, "hello")
	r.answer(1, statusOK, "world")
	if res := wantResult(t, out); res.err != nil || string(res.body) != "world" {
		t.Fatalf("got %+v", res)
	}
	r.wantRunning()
}

func TestEachStatusOfAReplyIsItsOwnError(t *testing.T) {
	for status, want := range map[byte]error{
		statusUnsupported: ErrRequestUnsupported,
		statusFailed:      ErrRequestFailed,
		statusBusy:        ErrRequestBusy,
	} {
		r := startNodeRig(t, idleHandler(), linkLimits{})
		out := r.ask(t.Context(), 1, nil)
		r.wantRequest(1, 1, "")
		r.answer(1, status, "")
		if res := wantResult(t, out); !errors.Is(res.err, want) || res.body != nil {
			t.Fatalf("status %d: %+v", status, res)
		}
	}
}

func TestARepliesIdIsOnlyEverTheRequestItNamesAndALateReplyReachesNoOtherRequest(t *testing.T) {
	r := startNodeRig(t, idleHandler(), linkLimits{})
	ctx, cancel := context.WithCancel(t.Context())
	first := r.ask(ctx, 1, []byte("one"))
	r.wantRequest(1, 1, "one")
	cancel()
	if res := wantResult(t, first); !errors.Is(res.err, context.Canceled) {
		t.Fatalf("got %+v", res)
	}
	second := r.ask(t.Context(), 1, []byte("two"))
	r.wantRequest(2, 1, "two")
	r.answer(1, statusOK, "meant for the first")
	wantWaiting(t, second)
	r.answer(2, statusOK, "for the second")
	if res := wantResult(t, second); res.err != nil || string(res.body) != "for the second" {
		t.Fatalf("got %+v", res)
	}
	r.answer(2, statusOK, "again")
	third := r.ask(t.Context(), 1, []byte("three"))
	r.wantRequest(3, 1, "three")
	wantWaiting(t, third)
	r.answer(3, statusOK, "ok")
	if res := wantResult(t, third); string(res.body) != "ok" {
		t.Fatalf("got %+v", res)
	}
	r.wantRunning()
}

func TestAReplyThatTheNodeCannotHaveAskedForEndsTheLink(t *testing.T) {
	for name, send := range map[string]func(r *nodeRig){
		"an id above the last issued": func(r *nodeRig) { r.harness.trySend(frameReply, 2, []byte{statusOK}) },
		"a status of zero":            func(r *nodeRig) { r.harness.trySend(frameReply, 1, []byte{0}) },
		"an unknown status":           func(r *nodeRig) { r.harness.trySend(frameReply, 1, []byte{statusBusy + 1}) },
		"no id":                       func(r *nodeRig) { r.harness.trySend(frameReply, 0, []byte{statusOK}) },
		"nothing in it":               func(r *nodeRig) { r.harness.trySend(frameReply, 1, nil) },
		"a failure with a body":       func(r *nodeRig) { r.harness.trySend(frameReply, 1, []byte{statusFailed, 'x'}) },
	} {
		t.Run(name, func(t *testing.T) {
			r := startNodeRig(t, idleHandler(), linkLimits{})
			out := r.ask(t.Context(), 1, nil)
			r.wantRequest(1, 1, "")
			send(r)
			if err := r.wantEnd(); err == nil {
				t.Fatal("no error")
			}
			if res := wantResult(t, out); !errors.Is(res.err, ErrLinkClosed) {
				t.Fatalf("got %+v", res)
			}
		})
	}
}

func TestARequestAtTheNodeEndsTheLink(t *testing.T) {
	r := startNodeRig(t, idleHandler(), linkLimits{})
	r.nodeLink()
	r.harness.trySend(frameRequest, 1, []byte{1})
	if err := r.wantEnd(); err == nil {
		t.Fatal("no error")
	}
}

func TestAtMostFourRequestsWaitAndAFifthWritesNothing(t *testing.T) {
	r := startNodeRig(t, idleHandler(), linkLimits{})
	var held []chan askResult
	for id := uint32(1); id <= 4; id++ {
		held = append(held, r.ask(t.Context(), 1, nil))
		r.wantRequest(id, 1, "")
	}
	link := r.nodeLink()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if _, err := link.Request(ctx, 1, nil); !errors.Is(err, ErrTooManyRequests) {
		t.Fatalf("got %v", err)
	}
	select {
	case f := <-r.harness.frames:
		t.Fatalf("a frame was written: %+v", f)
	case <-time.After(100 * time.Millisecond):
	}
	r.answer(3, statusOK, "")
	wantResult(t, held[2])
	out := r.ask(t.Context(), 1, nil)
	r.wantRequest(5, 1, "")
	r.answer(5, statusOK, "")
	wantResult(t, out)
}

func TestACancelledRequestFreesItsSlotAtOnce(t *testing.T) {
	r := startNodeRig(t, idleHandler(), linkLimits{})
	ctx, cancel := context.WithCancel(t.Context())
	var held []chan askResult
	for id := uint32(1); id <= 4; id++ {
		c := t.Context()
		if id == 2 {
			c = ctx
		}
		held = append(held, r.ask(c, 1, nil))
		r.wantRequest(id, 1, "")
	}
	cancel()
	wantResult(t, held[1])
	out := r.ask(t.Context(), 1, nil)
	r.wantRequest(5, 1, "")
	r.answer(5, statusOK, "")
	wantResult(t, out)
}

func TestARequestBodyOfTheLimitGoesAndOneByteMoreFailsBeforeAnyFrame(t *testing.T) {
	r := startNodeRig(t, idleHandler(), linkLimits{})
	link := r.nodeLink()
	if _, err := link.Request(t.Context(), 1, make([]byte, requestBodyLimit+1)); !errors.Is(err, ErrRequestTooLarge) {
		t.Fatalf("got %v", err)
	}
	select {
	case f := <-r.harness.frames:
		t.Fatalf("a frame was written: %+v", f)
	case <-time.After(100 * time.Millisecond):
	}
	out := r.ask(t.Context(), 1, bytes.Repeat([]byte("x"), requestBodyLimit))
	f, ok := r.harness.next(5 * time.Second)
	if !ok || f.kind != frameRequest || len(f.payload) != linkPayloadLimit {
		t.Fatalf("got %+v %v", f, ok)
	}
	r.answer(f.id, statusOK, "")
	wantResult(t, out)
}

func TestARequestWhoseContextIsAlreadyDoneWritesNothing(t *testing.T) {
	r := startNodeRig(t, idleHandler(), linkLimits{})
	link := r.nodeLink()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := link.Request(ctx, 1, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	select {
	case f := <-r.harness.frames:
		t.Fatalf("a frame was written: %+v", f)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestTheLinkEndingFailsEveryPendingRequestAndEveryLaterOne(t *testing.T) {
	r := startNodeRig(t, idleHandler(), linkLimits{})
	one := r.ask(t.Context(), 1, nil)
	r.wantRequest(1, 1, "")
	two := r.ask(t.Context(), 1, nil)
	r.wantRequest(2, 1, "")
	_ = r.gate.Close()
	_ = r.wantEnd()
	for _, out := range []chan askResult{one, two} {
		if res := wantResult(t, out); !errors.Is(res.err, ErrLinkClosed) {
			t.Fatalf("got %+v", res)
		}
	}
	if _, err := r.nodeLink().Request(t.Context(), 1, nil); !errors.Is(err, ErrLinkClosed) {
		t.Fatalf("got %v", err)
	}
}

func TestARequestAndItsReplyOutliveATunnelOfTheLink(t *testing.T) {
	r := startNodeRig(t, idleHandler(), linkLimits{})
	link := r.nodeLink()
	tunnel := r.harness.tunnel(1)
	waitSeq(t, link, 1)
	out := r.ask(t.Context(), 1, []byte("across"))
	r.wantRequest(1, 1, "across")
	_ = tunnel.Close()
	waitSeq(t, link, 2)
	wantWaiting(t, out)
	r.answer(1, statusOK, "delivered")
	if res := wantResult(t, out); res.err != nil || string(res.body) != "delivered" {
		t.Fatalf("got %+v", res)
	}
	r.wantRunning()
}

func TestBytesThatLookLikeAReplyInATunnelAreOnlyBytes(t *testing.T) {
	var served atomic.Int32
	handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served.Add(1) })
	r := startNodeRig(t, handler, linkLimits{})
	link := r.nodeLink()
	out := r.ask(t.Context(), 1, nil)
	r.wantRequest(1, 1, "")
	tunnel := r.harness.tunnel(1)
	waitSeq(t, link, 1)
	shaped := append(rawHeader(frameReply, 1, 2), statusOK, 'x')
	r.harness.send(frameData, 1, shaped)
	wantWaiting(t, out)
	_ = tunnel.Close()
	r.answer(1, statusOK, "")
	wantResult(t, out)
}

func TestTheLinkHookCanAskAtOnce(t *testing.T) {
	gate, node := net.Pipe()
	h := newGateHarness(t, gate)
	asked := make(chan askResult, 1)
	go func() {
		_ = serveNodeTunnels(t.Context(), node, idleHandler(), func(l *NodeLink) {
			b, err := l.Request(t.Context(), 3, []byte("hook"))
			asked <- askResult{b, err}
		}, linkLimits{})
	}()
	f, ok := h.next(5 * time.Second)
	if !ok || f.kind != frameRequest {
		t.Fatalf("got %+v %v", f, ok)
	}
	h.send(frameReply, f.id, []byte{statusOK, 'k'})
	if res := wantResult(t, asked); res.err != nil || string(res.body) != "k" {
		t.Fatalf("got %+v", res)
	}
}

func TestAnInvalidReplyEndsTheLinkEvenWhenItsRequestWasGivenUp(t *testing.T) {
	r := startNodeRig(t, idleHandler(), linkLimits{})
	ctx, cancel := context.WithCancel(t.Context())
	out := r.ask(ctx, 1, nil)
	r.wantRequest(1, 1, "")
	cancel()
	wantResult(t, out)
	r.harness.trySend(frameReply, 1, []byte{statusBusy + 1})
	if err := r.wantEnd(); err == nil {
		t.Fatal("no error")
	}
}

func (n *NodeLink) issuedCount() uint32 {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.issued
}

func TestRequestsReachTheWireInTheOrderOfTheirNumbersAndACancelledWaiterTakesNoNumber(t *testing.T) {
	r := startNodeRig(t, idleHandler(), linkLimits{})
	link := r.nodeLink()
	link.writer.mu.Lock()
	first := r.ask(t.Context(), 1, []byte("one"))
	for link.issuedCount() != 1 {
		time.Sleep(time.Millisecond)
	}
	ctx, cancel := context.WithCancel(t.Context())
	second := r.ask(ctx, 2, []byte("two"))
	third := r.ask(t.Context(), 3, []byte("three"))
	time.Sleep(100 * time.Millisecond)
	if n := link.issuedCount(); n != 1 {
		t.Fatalf("a request took number %d before the writer was free", n)
	}
	cancel()
	if res := wantResult(t, second); !errors.Is(res.err, context.Canceled) {
		t.Fatalf("got %+v", res)
	}
	link.writer.mu.Unlock()
	r.wantRequest(1, 1, "one")
	r.wantRequest(2, 3, "three")
	r.answer(1, statusOK, "")
	r.answer(2, statusOK, "")
	wantResult(t, first)
	wantResult(t, third)
}

func TestTheLastRequestNumberIsRefusedWithoutAWrapOrAFrame(t *testing.T) {
	r := startNodeRig(t, idleHandler(), linkLimits{})
	link := r.nodeLink()
	link.mu.Lock()
	link.issued = math.MaxUint32
	link.mu.Unlock()
	if _, err := link.Request(t.Context(), 1, nil); !errors.Is(err, ErrRequestIDs) {
		t.Fatalf("got %v", err)
	}
	select {
	case f := <-r.harness.frames:
		t.Fatalf("a frame was written: %+v", f)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestACallBlockedInTheWriterFailsWithTheLinkAndLeavesNothingPending(t *testing.T) {
	gate, node := net.Pipe()
	links := make(chan *NodeLink, 1)
	go func() {
		_ = serveNodeTunnels(t.Context(), node, idleHandler(), func(l *NodeLink) { links <- l }, linkLimits{})
	}()
	link := <-links
	out := make(chan askResult, 1)
	go func() {
		b, err := link.Request(t.Context(), 1, []byte("stuck"))
		out <- askResult{b, err}
	}()
	for link.issuedCount() != 1 {
		time.Sleep(time.Millisecond)
	}
	wantWaiting(t, out)
	_ = gate.Close()
	if res := wantResult(t, out); !errors.Is(res.err, ErrLinkClosed) {
		t.Fatalf("got %+v", res)
	}
	select {
	case <-link.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the link did not end")
	}
	link.mu.Lock()
	pending := len(link.pending)
	link.mu.Unlock()
	if pending != 0 {
		t.Fatalf("%d requests are left pending", pending)
	}
}

func TestAnsweredRequestsFreeTheirSlots(t *testing.T) {
	r := startNodeRig(t, idleHandler(), linkLimits{})
	for id := uint32(1); id <= 3*requestSlots; id++ {
		out := r.ask(t.Context(), 1, nil)
		r.wantRequest(id, 1, "")
		r.answer(id, statusOK, "")
		if res := wantResult(t, out); res.err != nil {
			t.Fatalf("request %d: %v", id, res.err)
		}
	}
}

func TestAReplyForARequestWhoseFrameHasNotStartedEndsTheLinkAndGivesTheCallerNoResult(t *testing.T) {
	r := startNodeRig(t, idleHandler(), linkLimits{})
	link := r.nodeLink()
	link.writer.mu.Lock()
	out := r.ask(t.Context(), 1, nil)
	for link.issuedCount() != 1 {
		time.Sleep(time.Millisecond)
	}
	r.harness.trySend(frameReply, 1, []byte{statusOK, 'x'})
	if err := r.wantEnd(); err == nil {
		t.Fatal("no error")
	}
	link.writer.mu.Unlock()
	if res := wantResult(t, out); !errors.Is(res.err, ErrLinkClosed) || res.body != nil {
		t.Fatalf("got %+v", res)
	}
}
