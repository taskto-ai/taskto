package nodes

import (
	"context"
	"errors"
	"io"
	"math"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

type spyTunnel struct {
	net.Conn
	onClose       func()
	writeDeadline atomic.Int32
	closed        atomic.Bool
	holdRead      chan struct{}
}

func (s *spyTunnel) SetReadDeadline(t time.Time) error {
	if s.holdRead != nil {
		<-s.holdRead
	}
	return s.Conn.SetReadDeadline(t)
}

func (s *spyTunnel) SetWriteDeadline(t time.Time) error {
	s.writeDeadline.Add(1)
	return s.Conn.SetWriteDeadline(t)
}

func (s *spyTunnel) Close() error {
	if s.closed.CompareAndSwap(false, true) && s.onClose != nil {
		s.onClose()
	}
	return s.Conn.Close()
}

type dialResult struct {
	conn net.Conn
	err  error
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type gateRig struct {
	t       *testing.T
	tunnel  gateTunnel
	records func() (gateRecord, recordState)
	dials   chan dialResult
	dialed  atomic.Int32
	seen    []gateRecord
	seenMu  sync.Mutex
	waits   *sleeps
	clock   *fakeClock
	node    net.Conn
	peer    net.Conn
	cancel  context.CancelFunc
	ctx     context.Context
	ended   chan error
	reports *reports
	harness *gateHarness
}

func newGateRig(t *testing.T, idle time.Duration, limits linkLimits) *gateRig {
	t.Helper()
	peer, node := net.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	r := &gateRig{t: t, dials: make(chan dialResult, 16), clock: &fakeClock{t: time.Unix(1000, 0)}, node: node, peer: peer, cancel: cancel, ctx: ctx, ended: make(chan error, 1), reports: &reports{}}
	r.waits = &sleeps{cancel: cancel}
	record := gateRecord{credential: testCredential(), server: "https://taskto.example", account: testAccount}
	r.records = always(record)
	r.tunnel = gateTunnel{
		load: func() (gateRecord, recordState) { return r.records() },
		dial: func(ctx context.Context, rec gateRecord) (net.Conn, error) {
			r.dialed.Add(1)
			r.seenMu.Lock()
			r.seen = append(r.seen, rec)
			r.seenMu.Unlock()
			select {
			case d := <-r.dials:
				return d.conn, d.err
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
		sleep:  r.waits.sleep,
		jitter: func(d time.Duration) time.Duration { return d },
		report: r.reports.add,
		now:    r.clock.now,
		idle:   idle,
		limits: limits,
	}
	return r
}

func (r *gateRig) start() {
	go func() { r.ended <- r.tunnel.run(r.ctx, r.peer) }()
}

func (r *gateRig) offer() net.Conn {
	near, far := net.Pipe()
	r.t.Cleanup(func() { _ = near.Close(); _ = far.Close() })
	r.dials <- dialResult{conn: near}
	return far
}

func (r *gateRig) takePin() {
	r.t.Helper()
	_ = r.node.SetReadDeadline(time.Now().Add(5 * time.Second))
	account, err := readPinFrame(r.node, pinCompleteWithin)
	if err != nil || account != testAccount {
		r.t.Fatalf("the pin: %+v %v", account, err)
	}
	_ = r.node.SetReadDeadline(time.Time{})
	r.harness = newGateHarness(r.t, r.node)
}

func (r *gateRig) wantFrame(kind byte, id uint32) linkFrame {
	r.t.Helper()
	f, ok := r.harness.next(5 * time.Second)
	if !ok || f.kind != kind || f.id != id {
		r.t.Fatalf("got %+v %v, want kind %d id %d", f, ok, kind, id)
	}
	return f
}

func (r *gateRig) wantEnd() error {
	r.t.Helper()
	select {
	case err := <-r.ended:
		return err
	case <-time.After(5 * time.Second):
		r.t.Fatal("the gate did not end")
		return nil
	}
}

func (r *gateRig) wantRunning() {
	r.t.Helper()
	select {
	case err := <-r.ended:
		r.t.Fatalf("the gate ended: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestTheGateStaysUpAcrossTunnelsPinsOnceAndNumbersThemInOrder(t *testing.T) {
	r := newGateRig(t, time.Hour, linkLimits{})
	first := r.offer()
	r.start()
	r.takePin()
	r.wantFrame(frameOpen, 1)
	if _, err := first.Write([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	if f := r.wantFrame(frameData, 1); string(f.payload) != "abc" {
		t.Fatalf("%q", f.payload)
	}
	_ = first.Close()
	r.wantFrame(frameClose, 1)
	r.wantRunning()
	second := r.offer()
	r.wantFrame(frameOpen, 2)
	_, _ = second.Write([]byte("xyz"))
	if f := r.wantFrame(frameData, 2); string(f.payload) != "xyz" {
		t.Fatalf("%q", f.payload)
	}
	_ = second.Close()
	r.wantFrame(frameClose, 2)
	r.wantRunning()
	r.cancel()
	if err := r.wantEnd(); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

func TestAnIdleTunnelIsClosedAfterTheLimitAndTheLinkStays(t *testing.T) {
	r := newGateRig(t, 150*time.Millisecond, linkLimits{})
	tunnel := r.offer()
	r.start()
	r.takePin()
	r.wantFrame(frameOpen, 1)
	start := time.Now()
	r.wantFrame(frameClose, 1)
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("the idle drop took %v", took)
	}
	_ = tunnel.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := tunnel.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("the tunnel was left open: %v", err)
	}
	r.wantRunning()
}

func TestTheNodeClosingATunnelClosesItAtTheGateWithoutAnAnswerAndTheLinkStays(t *testing.T) {
	r := newGateRig(t, time.Hour, linkLimits{})
	tunnel := r.offer()
	r.start()
	r.takePin()
	r.wantFrame(frameOpen, 1)
	r.harness.send(frameClose, 1, nil)
	_ = tunnel.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := tunnel.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("the tunnel was left open: %v", err)
	}
	next := r.offer()
	r.wantFrame(frameOpen, 2)
	_ = next
	r.wantRunning()
}

func TestOnlyALinkThatBreaksEndsTheGateInEveryStateItCanBeIn(t *testing.T) {
	for name, setup := range map[string]func(r *gateRig){
		"unpaired": func(r *gateRig) { r.records = func() (gateRecord, recordState) { return gateRecord{}, recordUnpaired } },
		"held by a protocol refusal": func(r *gateRig) {
			r.dials <- dialResult{err: errTunnelProtocol}
		},
		"dialing": func(r *gateRig) {},
		"waiting after a refusal": func(r *gateRig) {
			r.dials <- dialResult{err: errTunnelRefused}
			r.waits.hold = make(chan struct{})
		},
		"unknown record": func(r *gateRig) { r.records = func() (gateRecord, recordState) { return gateRecord{}, recordUnknown } },
	} {
		t.Run(name, func(t *testing.T) {
			r := newGateRig(t, time.Hour, linkLimits{})
			setup(r)
			r.start()
			time.Sleep(100 * time.Millisecond)
			_ = r.node.Close()
			if err := r.wantEnd(); err == nil || errors.Is(err, context.Canceled) {
				t.Fatalf("got %v", err)
			}
		})
	}
	t.Run("with a tunnel open", func(t *testing.T) {
		r := newGateRig(t, time.Hour, linkLimits{})
		tunnel := r.offer()
		r.start()
		r.takePin()
		r.wantFrame(frameOpen, 1)
		_ = r.node.Close()
		if err := r.wantEnd(); err == nil {
			t.Fatal("the gate outlived its link")
		}
		_ = tunnel.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, err := tunnel.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
			t.Fatalf("the tunnel was left open: %v", err)
		}
	})
}

func TestTheGatesContextEndsItInEveryStateAndClosesTheTunnel(t *testing.T) {
	r := newGateRig(t, time.Hour, linkLimits{})
	tunnel := r.offer()
	r.start()
	r.takePin()
	r.wantFrame(frameOpen, 1)
	r.cancel()
	if err := r.wantEnd(); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	_ = tunnel.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := tunnel.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("the tunnel was left open: %v", err)
	}
}

func TestAFrameTheGateMustNotReceiveEndsTheLinkAndNothingOfItIsApplied(t *testing.T) {
	frames := map[string]func(h *gateHarness){
		"an open":                    func(h *gateHarness) { h.trySend(frameOpen, 1, nil) },
		"data for a tunnel not yet":  func(h *gateHarness) { h.trySend(frameData, 2, []byte("x")) },
		"close for a tunnel not yet": func(h *gateHarness) { h.trySend(frameClose, 2, nil) },
		"a kind nobody sends":        func(h *gateHarness) { h.trySend(7, 1, []byte("x")) },
		"a request":                  func(h *gateHarness) { h.trySend(4, 1, []byte{1}) },
		"a reply":                    func(h *gateHarness) { h.trySend(5, 1, []byte{0}) },
		"data with nothing in it":    func(h *gateHarness) { h.trySend(frameData, 1, nil) },
	}
	for name, send := range frames {
		t.Run(name, func(t *testing.T) {
			r := newGateRig(t, time.Hour, linkLimits{})
			tunnel := r.offer()
			r.start()
			r.takePin()
			r.wantFrame(frameOpen, 1)
			send(r.harness)
			if err := r.wantEnd(); err == nil || errors.Is(err, context.Canceled) {
				t.Fatalf("got %v", err)
			}
			_ = tunnel.SetReadDeadline(time.Now().Add(2 * time.Second))
			if n, err := tunnel.Read(make([]byte, 8)); n != 0 || !errors.Is(err, io.EOF) {
				t.Fatalf("%d bytes reached the tunnel, %v", n, err)
			}
		})
	}
}

func TestLateFramesOfAClosedTunnelReachNobodyAndNeverTheNextTunnel(t *testing.T) {
	r := newGateRig(t, time.Hour, linkLimits{})
	first := r.offer()
	r.start()
	r.takePin()
	r.wantFrame(frameOpen, 1)
	_ = first.Close()
	r.wantFrame(frameClose, 1)
	second := r.offer()
	r.wantFrame(frameOpen, 2)
	r.harness.send(frameData, 1, []byte("late"))
	r.harness.send(frameClose, 1, nil)
	r.harness.send(frameData, 2, []byte("mine"))
	_ = second.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 16)
	n, err := second.Read(buf)
	if err != nil || string(buf[:n]) != "mine" {
		t.Fatalf("the second tunnel got %q, %v", buf[:n], err)
	}
	r.wantRunning()
}

func TestTheGatePinsOnceAndAChangedRecordEndsItBeforeAnyCallToTheServer(t *testing.T) {
	for name, changed := range map[string]cliowner.Account{
		"the user":     {User: testAccount.User + 1, Identity: testAccount.Identity},
		"the identity": {User: testAccount.User, Identity: "ffffffffffffffffffffffffffffffff"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newGateRig(t, time.Hour, linkLimits{})
			var loads atomic.Int32
			r.records = func() (gateRecord, recordState) {
				rec := gateRecord{credential: testCredential(), server: "https://taskto.example", account: testAccount}
				if loads.Add(1) > 1 {
					rec.account = changed
				}
				return rec, recordPaired
			}
			first := r.offer()
			r.start()
			r.takePin()
			r.wantFrame(frameOpen, 1)
			_ = first.Close()
			r.wantFrame(frameClose, 1)
			if err := r.wantEnd(); !errors.Is(err, errGateAccountChanged) {
				t.Fatalf("got %v", err)
			}
			if r.dialed.Load() != 1 {
				t.Fatalf("the server was called %d times, one with a record of another account", r.dialed.Load())
			}
		})
	}
}

func TestTheWaitGrowsAcrossShortTunnelsAndResetsOnlyAfterAStableOneMeasuredToTheEndOfTheCopy(t *testing.T) {
	r := newGateRig(t, time.Hour, linkLimits{})
	r.dials <- dialResult{err: errTunnelRefused}
	r.start()
	endAfter := func(lived time.Duration, cleanup time.Duration) {
		near, far := net.Pipe()
		spy := &spyTunnel{Conn: near, onClose: func() { r.clock.advance(cleanup) }}
		t.Cleanup(func() { _ = far.Close() })
		r.dials <- dialResult{conn: spy}
		if r.harness == nil {
			r.takePin()
		}
		r.wantFrame(frameOpen, uint32(len(r.waits.durations())&math.MaxInt32))
		r.clock.advance(lived)
		_ = far.Close()
		f, _ := r.harness.next(5 * time.Second)
		if f.kind != frameClose {
			t.Fatalf("%+v", f)
		}
	}
	waitFor := func(n int) {
		deadline := time.Now().Add(5 * time.Second)
		for len(r.waits.durations()) < n && time.Now().Before(deadline) {
			time.Sleep(2 * time.Millisecond)
		}
	}
	waitFor(1)
	endAfter(10*time.Second, 0)
	waitFor(2)
	endAfter(10*time.Second, 5*time.Minute)
	waitFor(3)
	endAfter(61*time.Second, 0)
	waitFor(4)
	endAfter(10*time.Second, 0)
	waitFor(5)
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, time.Second, 2 * time.Second}
	got := r.waits.durations()
	if len(got) < len(want) {
		t.Fatalf("waits %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("waits %v, want %v", got[:len(want)], want)
		}
	}
}

func TestATunnelWriteThatStallsClosesThatTunnelOnlyAndAControlFrameIsStillHeard(t *testing.T) {
	t.Run("the stall ends at the idle limit even while the server keeps sending", func(t *testing.T) {
		r := newGateRig(t, 300*time.Millisecond, linkLimits{})
		stalled := r.offer()
		r.start()
		r.takePin()
		r.wantFrame(frameOpen, 1)
		stop := make(chan struct{})
		defer close(stop)
		go func() {
			for {
				select {
				case <-stop:
					return
				case <-time.After(40 * time.Millisecond):
					if _, err := stalled.Write([]byte("k")); err != nil {
						return
					}
				}
			}
		}()
		r.harness.send(frameData, 1, []byte("nobody reads this"))
		deadline := time.After(3 * time.Second)
		for {
			f, ok := r.harness.next(3 * time.Second)
			if ok && f.kind == frameClose && f.id == 1 {
				break
			}
			select {
			case <-deadline:
				t.Fatal("a stalled write to a chatty server kept the tunnel open")
			default:
			}
		}
		r.offer()
		r.wantFrame(frameOpen, 2)
		r.wantRunning()
	})
	t.Run("a close arrives behind a stalled write", func(t *testing.T) {
		r := newGateRig(t, time.Hour, linkLimits{})
		stalled := r.offer()
		r.start()
		r.takePin()
		r.wantFrame(frameOpen, 1)
		r.harness.send(frameData, 1, []byte("nobody reads this"))
		time.Sleep(50 * time.Millisecond)
		r.harness.send(frameClose, 1, nil)
		_ = stalled.SetReadDeadline(time.Now().Add(3 * time.Second))
		for {
			if _, err := stalled.Read(make([]byte, 64)); err != nil {
				if !errors.Is(err, io.EOF) {
					t.Fatalf("the close was not heard behind the stalled write: %v", err)
				}
				break
			}
		}
		r.offer()
		r.wantFrame(frameOpen, 2)
	})
}

func TestTheGateRefreshesBothDeadlinesOfTheTunnelEachTimeRound(t *testing.T) {
	r := newGateRig(t, time.Hour, linkLimits{})
	near, far := net.Pipe()
	spy := &spyTunnel{Conn: near}
	t.Cleanup(func() { _ = far.Close() })
	r.dials <- dialResult{conn: spy}
	r.start()
	r.takePin()
	r.wantFrame(frameOpen, 1)
	for range 3 {
		_, _ = far.Write([]byte("x"))
		r.wantFrame(frameData, 1)
	}
	if spy.writeDeadline.Load() < 3 {
		t.Fatalf("the tunnel's write deadline was set %d times", spy.writeDeadline.Load())
	}
}

func TestPayloadsOfConsecutiveFramesAreNeverMixedWhenTheConsumerIsLate(t *testing.T) {
	r := newGateRig(t, time.Hour, linkLimits{})
	tunnel := r.offer()
	r.start()
	r.takePin()
	r.wantFrame(frameOpen, 1)
	r.harness.send(frameData, 1, []byte("first"))
	r.harness.send(frameData, 1, []byte("other"))
	r.harness.send(frameData, 1, []byte("third"))
	time.Sleep(50 * time.Millisecond)
	_ = tunnel.SetReadDeadline(time.Now().Add(5 * time.Second))
	got := make([]byte, 0, 15)
	buf := make([]byte, 15)
	for len(got) < 15 {
		n, err := tunnel.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, buf[:n]...)
	}
	if string(got) != "firstotherthird" {
		t.Fatalf("%q", got)
	}
}

func TestBytesThatLookLikeFramesAreOnlyBytesInBothDirections(t *testing.T) {
	look := append(rawHeader(frameClose, 1, 0), append(rawHeader(frameOpen, 9, 0), rawHeader(4, 1, 1)...)...)
	r := newGateRig(t, time.Hour, linkLimits{})
	tunnel := r.offer()
	r.start()
	r.takePin()
	r.wantFrame(frameOpen, 1)
	_, _ = tunnel.Write(look)
	var got []byte
	for len(got) < len(look) {
		got = append(got, r.wantFrame(frameData, 1).payload...)
	}
	if string(got) != string(look) {
		t.Fatalf("%x", got)
	}
	r.harness.send(frameData, 1, look)
	_ = tunnel.SetReadDeadline(time.Now().Add(5 * time.Second))
	back := make([]byte, 0, len(look))
	buf := make([]byte, len(look))
	for len(back) < len(look) {
		n, err := tunnel.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		back = append(back, buf[:n]...)
	}
	if string(back) != string(look) {
		t.Fatalf("%x", back)
	}
	r.wantRunning()
}

func TestTheGateRunsOutOfTunnelNumbersInsteadOfWrapping(t *testing.T) {
	a, b := net.Pipe()
	defer func() { _ = a.Close(); _ = b.Close() }()
	link := newGateLink(a, time.Hour, linkLimits{})
	link.last = math.MaxUint32 - 1
	h := newGateHarness(t, b)
	near, far := net.Pipe()
	defer func() { _ = far.Close() }()
	done := make(chan error, 1)
	go func() { _, err := link.carry(t.Context(), near, time.Now); done <- err }()
	f, _ := h.next(5 * time.Second)
	if f.kind != frameOpen || f.id != math.MaxUint32 {
		t.Fatalf("%+v", f)
	}
	_ = far.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	near2, far2 := net.Pipe()
	defer func() { _ = far2.Close() }()
	if _, err := link.carry(t.Context(), near2, time.Now); !errors.Is(err, errLinkTunnelNumbers) {
		t.Fatalf("got %v", err)
	}
	_ = far2.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := far2.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("the tunnel was left open: %v", err)
	}
}

func TestAWriteToATunnelIsBoundedEvenBeforeTheCopyHasRunItsFirstRound(t *testing.T) {
	r := newGateRig(t, 200*time.Millisecond, linkLimits{})
	near, far := net.Pipe()
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold); _ = far.Close() })
	spy := &spyTunnel{Conn: near, holdRead: hold}
	r.dials <- dialResult{conn: spy}
	r.start()
	r.takePin()
	r.wantFrame(frameOpen, 1)
	r.harness.send(frameData, 1, []byte("nobody reads this"))
	deadline := time.Now().Add(2 * time.Second)
	for !spy.closed.Load() {
		if time.Now().After(deadline) {
			t.Fatal("a write to a tunnel nobody reads was not bounded")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

type deadlineConn struct {
	net.Conn
	firstSet chan struct{}
	release  chan struct{}
	wrote    chan struct{}
	sets     atomic.Int32
}

func (c *deadlineConn) SetWriteDeadline(t time.Time) error {
	if c.sets.Add(1) == 1 && c.firstSet != nil {
		close(c.firstSet)
		<-c.release
	}
	return c.Conn.SetWriteDeadline(t)
}

func (c *deadlineConn) Write(p []byte) (int, error) {
	select {
	case c.wrote <- struct{}{}:
	default:
	}
	return len(p), nil
}

func TestADeliveryNeverStartsBetweenTheRefreshsCheckAndItsDeadline(t *testing.T) {
	near, far := net.Pipe()
	t.Cleanup(func() { _ = far.Close(); _ = near.Close() })
	conn := &deadlineConn{Conn: near, firstSet: make(chan struct{}), release: make(chan struct{}), wrote: make(chan struct{}, 1)}
	state := &gateTunnelState{id: 1, conn: conn}
	refreshed := make(chan error, 1)
	go func() { refreshed <- state.refreshWriteDeadline(time.Now().Add(time.Hour)) }()
	<-conn.firstSet
	delivered := make(chan error, 1)
	go func() { delivered <- state.deliver([]byte("x"), time.Hour) }()
	select {
	case <-conn.wrote:
		t.Fatal("a write started while the refresh was still setting the deadline it had decided on")
	case <-time.After(150 * time.Millisecond):
	}
	close(conn.release)
	if err := <-refreshed; err != nil {
		t.Fatal(err)
	}
	if err := <-delivered; err != nil {
		t.Fatal(err)
	}
	select {
	case <-conn.wrote:
	default:
		t.Fatal("the delivery never wrote")
	}
}

func TestARefreshNeverTouchesTheDeadlineOfAWriteInProgress(t *testing.T) {
	near, far := net.Pipe()
	t.Cleanup(func() { _ = far.Close(); _ = near.Close() })
	conn := &deadlineConn{Conn: near, wrote: make(chan struct{}, 1)}
	state := &gateTunnelState{id: 1, conn: near}
	state.conn = &blockingWrite{deadlineConn: conn, started: make(chan struct{}), release: make(chan struct{})}
	bw := state.conn.(*blockingWrite)
	done := make(chan error, 1)
	go func() { done <- state.deliver([]byte("x"), time.Hour) }()
	<-bw.started
	before := conn.sets.Load()
	if err := state.refreshWriteDeadline(time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if conn.sets.Load() != before {
		t.Fatal("the refresh changed the deadline of a write in progress")
	}
	close(bw.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

type blockingWrite struct {
	*deadlineConn
	started chan struct{}
	release chan struct{}
}

func (b *blockingWrite) Write(p []byte) (int, error) {
	close(b.started)
	<-b.release
	return len(p), nil
}

func TestAWriteThatStartsLateInTheWindowOfTheLastRefreshGetsAFullWindow(t *testing.T) {
	near, far := net.Pipe()
	t.Cleanup(func() { _ = far.Close(); _ = near.Close() })
	state := &gateTunnelState{id: 1, conn: near}
	if err := state.refreshWriteDeadline(time.Now().Add(150 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	go func() {
		time.Sleep(150 * time.Millisecond)
		_, _ = io.ReadFull(far, make([]byte, 1))
	}()
	if err := state.deliver([]byte("x"), time.Second); err != nil {
		t.Fatalf("a write that began with 50 ms of the last window left was cut short: %v", err)
	}
}

type closeSpy struct {
	net.Conn
	closeStarted chan struct{}
	entered      chan struct{}
	writes       atomic.Int32
	closed       atomic.Bool
	afterClose   atomic.Int32
}

func (c *closeSpy) SetWriteDeadline(t time.Time) error {
	if c.closed.Load() {
		c.afterClose.Add(1)
	}
	return c.Conn.SetWriteDeadline(t)
}

func (c *closeSpy) Write(p []byte) (int, error) {
	if c.closed.Load() {
		c.afterClose.Add(1)
		return len(p), nil
	}
	if c.writes.Add(1) == 1 {
		close(c.entered)
		<-c.closeStarted
	}
	return len(p), nil
}

func (c *closeSpy) Close() error {
	if c.closed.CompareAndSwap(false, true) {
		close(c.closeStarted)
		time.Sleep(100 * time.Millisecond)
	}
	return c.Conn.Close()
}

func TestADeliveryThatStartsAfterTheTunnelBeganToCloseSetsNoDeadlineAndWritesNothing(t *testing.T) {
	for name, end := range map[string]func(h *gateHarness, cancel context.CancelFunc, far net.Conn){
		"the node closes it":         func(h *gateHarness, _ context.CancelFunc, _ net.Conn) { h.send(frameClose, 1, nil) },
		"the gate's context ends":    func(_ *gateHarness, cancel context.CancelFunc, _ net.Conn) { cancel() },
		"the server ends the tunnel": func(_ *gateHarness, _ context.CancelFunc, far net.Conn) { _ = far.Close() },
	} {
		t.Run(name, func(t *testing.T) {
			peer, node := net.Pipe()
			t.Cleanup(func() { _ = peer.Close(); _ = node.Close() })
			h := newGateHarness(t, node)
			link := newGateLink(peer, time.Hour, linkLimits{})
			go func() { _ = link.readLoop() }()
			near, far := net.Pipe()
			t.Cleanup(func() { _ = near.Close(); _ = far.Close() })
			spy := &closeSpy{Conn: near, closeStarted: make(chan struct{}), entered: make(chan struct{})}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			carried := make(chan error, 1)
			go func() { _, err := link.carry(ctx, spy, time.Now); carried <- err }()
			if f, ok := h.next(5 * time.Second); !ok || f.kind != frameOpen {
				t.Fatalf("no open: %v %v", f, ok)
			}
			h.send(frameData, 1, []byte("first"))
			select {
			case <-spy.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("the first delivery never started")
			}
			h.send(frameData, 1, []byte("second"))
			time.Sleep(50 * time.Millisecond)
			end(h, cancel, far)
			select {
			case err := <-carried:
				if err != nil {
					t.Fatalf("the tunnel ended with an error: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the tunnel did not end")
			}
			if spy.afterClose.Load() != 0 {
				t.Fatalf("%d deadline or write calls reached the tunnel after its close began", spy.afterClose.Load())
			}
		})
	}
}

func TestADeliveryAndARefreshAfterTheTunnelWasShutDoNothing(t *testing.T) {
	near, far := net.Pipe()
	t.Cleanup(func() { _ = far.Close(); _ = near.Close() })
	conn := &deadlineConn{Conn: near, wrote: make(chan struct{}, 1)}
	state := &gateTunnelState{id: 1, conn: conn}
	state.close()
	if err := state.deliver([]byte("x"), time.Hour); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("deliver: %v", err)
	}
	if err := state.refreshWriteDeadline(time.Now().Add(time.Hour)); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("refresh: %v", err)
	}
	if conn.sets.Load() != 0 {
		t.Fatalf("%d deadlines were set on a closed tunnel", conn.sets.Load())
	}
	select {
	case <-conn.wrote:
		t.Fatal("a closed tunnel was written to")
	default:
	}
}
