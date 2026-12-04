package nodes

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
)

type nodeRig struct {
	t       *testing.T
	gate    net.Conn
	harness *gateHarness
	link    chan *NodeLink
	ended   chan error
	cancel  context.CancelFunc
}

func startNodeRig(t *testing.T, handler http.Handler, limits linkLimits) *nodeRig {
	t.Helper()
	gate, node := net.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	r := &nodeRig{t: t, gate: gate, link: make(chan *NodeLink, 1), ended: make(chan error, 1), cancel: cancel}
	go func() {
		r.ended <- serveNodeTunnels(ctx, node, handler, func(l *NodeLink) { r.link <- l }, limits)
	}()
	r.harness = newGateHarness(t, gate)
	return r
}

func (r *nodeRig) nodeLink() *NodeLink {
	r.t.Helper()
	select {
	case l := <-r.link:
		r.link <- l
		return l
	case <-time.After(5 * time.Second):
		r.t.Fatal("the link hook was not called")
		return nil
	}
}

func (r *nodeRig) wantEnd() error {
	r.t.Helper()
	select {
	case err := <-r.ended:
		return err
	case <-time.After(5 * time.Second):
		r.t.Fatal("the node kept serving")
		return nil
	}
}

func (r *nodeRig) wantRunning() {
	r.t.Helper()
	select {
	case err := <-r.ended:
		r.t.Fatalf("the node ended: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
}

func counterHandler() (http.Handler, *atomic.Int32) {
	var n atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/n", func(w http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprint(w, n.Add(1)) })
	return mux, &n
}

func waitSeq(t *testing.T, l *NodeLink, want uint64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, seq := l.State(); seq >= want {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	_, seq := l.State()
	t.Fatalf("seq %d, want %d", seq, want)
}

func TestTheNodeAndItsHandlerOutliveTunnelsAndAnOldRequestEndsWithItsTunnel(t *testing.T) {
	counter, _ := counterHandler()
	started, released := make(chan struct{}), make(chan struct{})
	mux := http.NewServeMux()
	mux.Handle("/n", counter)
	mux.HandleFunc("/wait", func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(released)
	})
	r := startNodeRig(t, mux, linkLimits{})
	link := r.nodeLink()
	one := r.harness.tunnel(1)
	cc := h2Client(t, one)
	if status, body := get(t, cc, "/n"); status != 200 || body != "1" {
		t.Fatalf("%d %q", status, body)
	}
	go func() { _, _ = get(t, cc, "/wait") }()
	<-started
	_ = one.Close()
	select {
	case <-released:
	case <-time.After(5 * time.Second):
		t.Fatal("a request of a tunnel that ended kept its context")
	}
	waitSeq(t, link, 2)
	if up, seq := link.State(); up || seq != 2 {
		t.Fatalf("after the tunnel: %v %d", up, seq)
	}
	r.wantRunning()
	two := r.harness.tunnel(2)
	if status, body := get(t, h2Client(t, two), "/n"); status != 200 || body != "2" {
		t.Fatalf("the second tunnel did not reach the same handler: %d %q", status, body)
	}
	if up, seq := link.State(); !up || seq != 3 {
		t.Fatalf("after the second open: %v %d", up, seq)
	}
	r.wantRunning()
}

func TestTheTunnelStateIsUpExactlyWhileOneIsOpenAndSeqCountsEveryTransition(t *testing.T) {
	handler, _ := counterHandler()
	r := startNodeRig(t, handler, linkLimits{})
	link := r.nodeLink()
	if up, seq := link.State(); up || seq != 0 {
		t.Fatalf("at the start: %v %d", up, seq)
	}
	changed := link.Changed()
	select {
	case <-changed:
		t.Fatal("a change before any")
	default:
	}
	r.harness.tunnel(1)
	<-changed
	if up, seq := link.State(); !up || seq != 1 {
		t.Fatalf("%v %d", up, seq)
	}
	waiting := link.Changed()
	r.harness.send(frameClose, 1, nil)
	<-waiting
	if up, seq := link.State(); up || seq != 2 {
		t.Fatalf("%v %d", up, seq)
	}
	observer := link.Changed()
	r.harness.tunnel(2)
	waitSeq(t, link, 3)
	r.harness.send(frameClose, 2, nil)
	r.harness.tunnel(3)
	waitSeq(t, link, 5)
	select {
	case <-observer:
	default:
		t.Fatal("the channel taken before the transitions was not closed")
	}
	if up, seq := link.State(); !up || seq != 5 {
		t.Fatalf("an observer that was late sees %v %d, which tells it two transitions passed", up, seq)
	}
}

func TestTheStateIsReadWithoutMissingATransitionWhileTunnelsComeAndGo(t *testing.T) {
	handler, _ := counterHandler()
	r := startNodeRig(t, handler, linkLimits{})
	link := r.nodeLink()
	var last atomic.Uint64
	done := make(chan struct{})
	go func() {
		defer close(done)
		var seen uint64
		for seen < 40 {
			changed := link.Changed()
			_, seq := link.State()
			if seq < seen {
				t.Errorf("seq went back from %d to %d", seen, seq)
				return
			}
			if seq > seen {
				seen = seq
				last.Store(seen)
				continue
			}
			<-changed
		}
	}()
	for id := uint32(1); id <= 20; id++ {
		r.harness.tunnel(id)
		r.harness.send(frameClose, id, nil)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("the observer stopped at %d of 40 transitions", last.Load())
	}
}

func TestTheLinkEndingSettlesTheStateAndTellsAnObserverThatIsAlreadyDown(t *testing.T) {
	handler, _ := counterHandler()
	for name, up := range map[string]bool{"while down": false, "while up": true} {
		t.Run(name, func(t *testing.T) {
			r := startNodeRig(t, handler, linkLimits{})
			link := r.nodeLink()
			if up {
				r.harness.tunnel(1)
				waitSeq(t, link, 1)
			}
			_, before := link.State()
			changed := link.Changed()
			select {
			case <-link.Done():
				t.Fatal("done before the link ended")
			default:
			}
			_ = r.gate.Close()
			if err := r.wantEnd(); !errors.Is(err, errNodeLinkClosed) {
				t.Fatalf("got %v", err)
			}
			select {
			case <-link.Done():
			default:
				t.Fatal("the link ended without Done")
			}
			upNow, seq := link.State()
			if upNow || (up && (seq != before+1)) || (!up && seq != before) {
				t.Fatalf("the state after the end: %v %d (was %d)", upNow, seq, before)
			}
			if up {
				select {
				case <-changed:
				default:
					t.Fatal("the end of a link with a tunnel up was not a change")
				}
			}
		})
	}
}

func TestAFrameTheNodeMustNotReceiveEndsTheLink(t *testing.T) {
	handler, _ := counterHandler()
	for name, frames := range map[string]func(h *gateHarness){
		"an open with a payload":        func(h *gateHarness) { h.trySend(frameOpen, 1, []byte("x")) },
		"an open that is not the first": func(h *gateHarness) { h.trySend(frameOpen, 2, nil) },
		"an open while one is open":     func(h *gateHarness) { h.send(frameOpen, 1, nil); h.trySend(frameOpen, 2, nil) },
		"an open that repeats a number": func(h *gateHarness) {
			h.send(frameOpen, 1, nil)
			h.send(frameClose, 1, nil)
			h.trySend(frameOpen, 1, nil)
		},
		"an open that skips a number": func(h *gateHarness) {
			h.send(frameOpen, 1, nil)
			h.send(frameClose, 1, nil)
			h.trySend(frameOpen, 3, nil)
		},
		"data before any tunnel":         func(h *gateHarness) { h.trySend(frameData, 1, []byte("x")) },
		"data for a tunnel not yet":      func(h *gateHarness) { h.send(frameOpen, 1, nil); h.trySend(frameData, 2, []byte("x")) },
		"close before any tunnel":        func(h *gateHarness) { h.trySend(frameClose, 1, nil) },
		"close for a tunnel not yet":     func(h *gateHarness) { h.send(frameOpen, 1, nil); h.trySend(frameClose, 2, nil) },
		"a request":                      func(h *gateHarness) { h.trySend(4, 1, []byte{1}) },
		"a reply":                        func(h *gateHarness) { h.trySend(5, 1, []byte{0}) },
		"a kind nobody sends":            func(h *gateHarness) { h.trySend(0, 1, []byte{1}) },
		"data with nothing in it":        func(h *gateHarness) { h.send(frameOpen, 1, nil); h.trySend(frameData, 1, nil) },
		"a frame with no number":         func(h *gateHarness) { h.trySend(frameClose, 0, nil) },
		"a header of an oversize length": func(h *gateHarness) { _, _ = h.conn.Write(rawHeader(frameData, 1, linkPayloadLimit+1)) },
	} {
		t.Run(name, func(t *testing.T) {
			r := startNodeRig(t, handler, linkLimits{})
			frames(r.harness)
			if err := r.wantEnd(); !errors.Is(err, errNodeLinkClosed) || errors.Is(err, io.EOF) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestLateFramesOfAClosedTunnelNeverReachTheNextOneOrCloseIt(t *testing.T) {
	handler, _ := counterHandler()
	r := startNodeRig(t, handler, linkLimits{})
	link := r.nodeLink()
	one := r.harness.tunnel(1)
	_ = h2Client(t, one)
	r.harness.send(frameClose, 1, nil)
	waitSeq(t, link, 2)
	two := r.harness.tunnel(2)
	cc := h2Client(t, two)
	r.harness.send(frameData, 1, []byte("garbage that would break the second tunnel's HTTP/2"))
	r.harness.send(frameClose, 1, nil)
	if status, body := get(t, cc, "/n"); status != 200 || body != "1" {
		t.Fatalf("the second tunnel was harmed: %d %q", status, body)
	}
	if up, _ := link.State(); !up {
		t.Fatal("a late close of tunnel 1 closed tunnel 2")
	}
	r.wantRunning()
}

func TestAStreamsDataIsCutIntoFramesAndTheInboxOverflowEndsOnlyThatTunnel(t *testing.T) {
	t.Run("a big answer arrives in frames within the limit", func(t *testing.T) {
		mux := http.NewServeMux()
		mux.HandleFunc("/big", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(strings.Repeat("z", 300<<10)))
		})
		r := startNodeRig(t, mux, linkLimits{})
		cc := h2Client(t, r.harness.tunnel(1))
		status, body := get(t, cc, "/big")
		if status != 200 || len(body) != 300<<10 {
			t.Fatalf("%d %d", status, len(body))
		}
	})
	overflow := func(t *testing.T, limits linkLimits, push func(s *nodeStream)) {
		t.Helper()
		gate, node := net.Pipe()
		h := newGateHarness(t, gate)
		n := newNodeLink(node, limits)
		n.mu.Lock()
		s := newNodeStream(n, 1)
		n.stream = s
		n.last = 1
		n.transitionLocked(true)
		n.mu.Unlock()
		push(s)
		f, ok := h.next(5 * time.Second)
		if !ok || f.kind != frameClose || f.id != 1 {
			t.Fatalf("%+v %v", f, ok)
		}
		if up, seq := n.State(); up || seq != 2 {
			t.Fatalf("%v %d", up, seq)
		}
	}
	t.Run("past its size", func(t *testing.T) {
		overflow(t, linkLimits{inbox: 128, write: time.Minute}, func(s *nodeStream) {
			for range 10 {
				s.inbox.push(make([]byte, 64))
			}
		})
	})
	t.Run("a stream nobody reads", func(t *testing.T) {
		start := time.Now()
		overflow(t, linkLimits{write: 150 * time.Millisecond}, func(s *nodeStream) { s.inbox.push([]byte("x")) })
		if time.Since(start) > 3*time.Second {
			t.Fatal("the stall took too long")
		}
	})
}

func TestAHandlerThatIgnoresItsContextBlocksNeitherAReplacementTunnelNorTheEndOfTheLink(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	entered := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/stuck", func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
	})
	counter, _ := counterHandler()
	mux.Handle("/n", counter)
	r := startNodeRig(t, mux, linkLimits{})
	link := r.nodeLink()
	one := r.harness.tunnel(1)
	cc := h2Client(t, one)
	go func() { _, _ = get(t, cc, "/stuck") }()
	<-entered
	r.harness.send(frameClose, 1, nil)
	waitSeq(t, link, 2)
	two := r.harness.tunnel(2)
	if status, body := get(t, h2Client(t, two), "/n"); status != 200 || body != "1" {
		t.Fatalf("a stuck handler of tunnel 1 blocked tunnel 2: %d %q", status, body)
	}
	_ = r.gate.Close()
	if err := r.wantEnd(); !errors.Is(err, errNodeLinkClosed) {
		t.Fatalf("a stuck handler held the end of the link: %v", err)
	}
}

func TestTheLinkHookRunsOnceWhileTheReaderAlreadyServesAndTheNodeEndsWithItsContext(t *testing.T) {
	handler, _ := counterHandler()
	gate, node := net.Pipe()
	h := newGateHarness(t, gate)
	var calls atomic.Int32
	ctx, cancel := context.WithCancel(t.Context())
	opened := make(chan bool, 1)
	ended := make(chan error, 1)
	go func() {
		ended <- serveNodeTunnels(ctx, node, handler, func(l *NodeLink) {
			calls.Add(1)
			changed := l.Changed()
			go func() {
				h.tunnel(1)
			}()
			<-changed
			up, _ := l.State()
			opened <- up
		}, linkLimits{})
	}()
	select {
	case up := <-opened:
		if !up {
			t.Fatal("the hook did not see the tunnel open while it was still running")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the reader did not run while the hook ran")
	}
	cancel()
	select {
	case err := <-ended:
		if !errors.Is(err, errNodeLinkClosed) {
			t.Fatalf("got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the node outlived its context")
	}
	if calls.Load() != 1 {
		t.Fatalf("the hook ran %d times", calls.Load())
	}
}

func TestALinkWriteThatStallsEndsTheNode(t *testing.T) {
	handler, _ := counterHandler()
	gate, node := net.Pipe()
	ended := make(chan error, 1)
	go func() {
		ended <- serveNodeTunnels(t.Context(), node, handler, nil, linkLimits{write: 150 * time.Millisecond})
	}()
	w := &linkWriter{conn: gate, limit: 5 * time.Second}
	if err := w.write(frameOpen, 1, nil); err != nil {
		t.Fatal(err)
	}
	if err := w.write(frameData, 1, []byte("PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-ended:
		if !errors.Is(err, errNodeLinkClosed) {
			t.Fatalf("got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a gate that never reads kept the node's link open")
	}
	_ = gate.Close()
}

func TestTheNodeSendsItsStreamsEndAsACloseOnceAndNeverEchoesTheGatesClose(t *testing.T) {
	handler, _ := counterHandler()
	r := startNodeRig(t, handler, linkLimits{})
	link := r.nodeLink()
	r.harness.send(frameOpen, 1, nil)
	waitSeq(t, link, 1)
	r.harness.send(frameClose, 1, nil)
	waitSeq(t, link, 2)
	select {
	case f, ok := <-r.harness.frames:
		t.Fatalf("the node answered the gate's close with %+v %v", f, ok)
	case <-time.After(300 * time.Millisecond):
	}
}

func TestAStreamThatEndedWritesNothingToTheLink(t *testing.T) {
	gate, node := net.Pipe()
	h := newGateHarness(t, gate)
	n := newNodeLink(node, linkLimits{})
	s := newNodeStream(n, 1)
	s.end(false)
	if written, err := s.conn.Write([]byte("late")); err == nil || written != 0 {
		t.Fatalf("a stream that ended wrote %d bytes: %v", written, err)
	}
	select {
	case f, ok := <-h.frames:
		t.Fatalf("a frame went out for an ended stream: %+v %v", f, ok)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestTheNodeLinkIsTheTunnelStateTheWorkersGraceStopWatches(t *testing.T) {
	var state cliworker.TunnelState = (*NodeLink)(nil)
	_ = state
}

func TestTheContextAndTheLinkEndSettleTheNodeWhileTheHookStillRuns(t *testing.T) {
	for name, end := range map[string]func(cancel context.CancelFunc, gate net.Conn){
		"the node's context ends": func(cancel context.CancelFunc, _ net.Conn) { cancel() },
		"the link breaks":         func(_ context.CancelFunc, gate net.Conn) { _ = gate.Close() },
	} {
		t.Run(name, func(t *testing.T) {
			handler, _ := counterHandler()
			gate, node := net.Pipe()
			t.Cleanup(func() { _ = gate.Close() })
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			inHook := make(chan *NodeLink, 1)
			hookEnded := make(chan struct{})
			ended := make(chan error, 1)
			go func() {
				ended <- serveNodeTunnels(ctx, node, handler, func(l *NodeLink) {
					inHook <- l
					<-l.Done()
					close(hookEnded)
				}, linkLimits{})
			}()
			link := <-inHook
			end(cancel, gate)
			select {
			case <-link.Done():
			case <-time.After(5 * time.Second):
				t.Fatal("the link's end was not announced while the hook still ran")
			}
			select {
			case err := <-ended:
				if !errors.Is(err, errNodeLinkClosed) {
					t.Fatalf("got %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the node did not end while the hook still ran")
			}
			select {
			case <-hookEnded:
			default:
				t.Fatal("the node ended without the hook having returned")
			}
		})
	}
}

func TestTheNodeStopsWaitingForAHookThatStaysBlockedAfterTheLinkEnded(t *testing.T) {
	handler, _ := counterHandler()
	gate, node := net.Pipe()
	t.Cleanup(func() { _ = gate.Close() })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	inHook := make(chan struct{})
	ended := make(chan error, 1)
	go func() {
		ended <- serveNodeTunnels(ctx, node, handler, func(l *NodeLink) {
			close(inHook)
			<-l.Done()
			<-hold
		}, linkLimits{write: 100 * time.Millisecond})
	}()
	<-inHook
	started := time.Now()
	cancel()
	select {
	case err := <-ended:
		if !errors.Is(err, errNodeLinkClosed) {
			t.Fatalf("got %v", err)
		}
		if time.Since(started) < 80*time.Millisecond {
			t.Fatalf("the node returned before the hook's wait could have run out: %v", time.Since(started))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the node kept waiting for a hook past the write limit")
	}
}
