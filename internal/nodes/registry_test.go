package nodes

import (
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type tunnelCloser struct{ closed atomic.Int32 }

func (c *tunnelCloser) Close() error { c.closed.Add(1); return nil }

func TestReservationJoin(t *testing.T) {
	r := NewRegistry()
	defer expectTunnelClose(t, r)
	e, ticket, err := r.Reserve(1, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Claim(2, ticket) != nil || r.Claim(1, ticket+"x") != nil || r.Claim(1, "") != nil {
		t.Fatal("accepted wrong node or ticket")
	}
	if r.Claim(1, ticket) != e {
		t.Fatal("ticket not found")
	}
	const count = 32
	var successes atomic.Int32
	var wg sync.WaitGroup
	for range count {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if e.Join(&tunnelCloser{}) {
				successes.Add(1)
			}
		}()
	}
	wg.Wait()
	if successes.Load() != 1 || r.Claim(1, ticket) != nil {
		t.Fatal("slot accepted more than one join")
	}
	if _, _, err := r.Reserve(1, 1, nil); !errors.Is(err, ErrTunnelBusy) {
		t.Fatalf("busy: %v", err)
	}
}

func TestReservationExpiry(t *testing.T) {
	r := NewRegistry()
	r.lifetime = 20 * time.Millisecond
	defer expectTunnelClose(t, r)
	e, ticket, err := r.Reserve(1, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-e.done:
	case <-time.After(time.Second):
		t.Fatal("expiry did not clean up")
	}
	if r.Claim(1, ticket) != nil || e.Join(&tunnelCloser{}) || r.Current(1) != nil {
		t.Fatal("expired reservation usable")
	}
	if _, _, err := r.Reserve(1, 1, nil); err != nil {
		t.Fatal(err)
	}
}

func TestReservationReplacementAndClose(t *testing.T) {
	r := NewRegistry()
	old, _, err := r.Reserve(1, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := &tunnelCloser{}
	if !old.Join(c) {
		t.Fatal("join failed")
	}
	next, ticket, err := r.Reserve(1, 1, old)
	if err != nil {
		t.Fatal(err)
	}
	if c.closed.Load() != 1 {
		t.Fatal("replacement did not close old connection")
	}
	expectTunnelClose(t, old)
	if r.Claim(1, ticket) != next {
		t.Fatal("old cleanup removed replacement")
	}
	if _, _, err := r.Reserve(1, 1, old); !errors.Is(err, ErrTunnelBusy) {
		t.Fatalf("stale replacement: %v", err)
	}
	c2 := &tunnelCloser{}
	if !next.Join(c2) {
		t.Fatal("join failed")
	}
	expectTunnelClose(t, next)
	expectTunnelClose(t, next)
	if c2.closed.Load() != 1 || r.Current(1) != nil {
		t.Fatal("revocation failed")
	}
	expectTunnelClose(t, r)
	if _, _, err := r.Reserve(2, 1, nil); !errors.Is(err, ErrRefused) {
		t.Fatalf("closed registry: %v", err)
	}
}

func TestRegistryCloseAndCapacity(t *testing.T) {
	r := NewRegistry()
	for i := int64(1); i <= maxTunnelReservations; i++ {
		if _, _, err := r.Reserve(i, 1, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := r.Reserve(maxTunnelReservations+1, 1, nil); !errors.Is(err, ErrTunnelBusy) {
		t.Fatalf("capacity: %v", err)
	}
	expectTunnelClose(t, r)
	expectTunnelClose(t, r)
}

func TestConcurrentReplacement(t *testing.T) {
	r := NewRegistry()
	defer expectTunnelClose(t, r)
	old, _, err := r.Reserve(1, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := r.Reserve(1, 1, old); err == nil {
				wins.Add(1)
			} else if !errors.Is(err, ErrTunnelBusy) {
				t.Errorf("replace: %v", err)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("replacement winners: %d", wins.Load())
	}
}

func TestRegistryCloseEndsConnections(t *testing.T) {
	r := NewRegistry()
	e, _, err := r.Reserve(1, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := &tunnelCloser{}
	if !e.Join(c) {
		t.Fatal("join failed")
	}
	expectTunnelClose(t, r)
	expectTunnelClose(t, e)
	if c.closed.Load() != 1 {
		t.Fatal("shutdown did not close connection once")
	}
}

func expectTunnelClose(t *testing.T, closer io.Closer) {
	t.Helper()
	if err := closer.Close(); err != nil {
		t.Errorf("close: %v", err)
	}
}

type blockingTunnelCloser struct {
	started chan struct{}
	release chan struct{}
}

func (c *blockingTunnelCloser) Close() error {
	close(c.started)
	<-c.release
	return nil
}

func expectTunnelSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for tunnel close")
	}
}

func TestReplacementStartsDeadlineAfterPredecessorCloses(t *testing.T) {
	r := NewRegistry()
	defer expectTunnelClose(t, r)
	old, ticket, err := r.Reserve(1, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	blocked := &blockingTunnelCloser{make(chan struct{}), release}
	if !old.Join(blocked) {
		t.Fatal("join failed")
	}
	type result struct {
		reservation *Reservation
		ticket      string
		err         error
	}
	replacement := make(chan result, 1)
	go func() {
		entry, ticket, err := r.Reserve(1, 1, old)
		replacement <- result{entry, ticket, err}
	}()
	expectTunnelSignal(t, blocked.started)
	if r.Current(1) != old || r.Claim(1, ticket) != nil || old.Join(&tunnelCloser{}) {
		t.Fatal("closing reservation released or accepted a join")
	}
	if _, _, err := r.Reserve(1, 1, old); !errors.Is(err, ErrTunnelBusy) {
		t.Fatalf("second replacement: %v", err)
	}
	releasedAt := time.Now()
	unblock()
	select {
	case next := <-replacement:
		if next.err != nil || next.reservation.deadline.Before(releasedAt.Add(r.lifetime)) ||
			r.Claim(1, next.ticket) != next.reservation {
			t.Fatalf("replacement failed or lost its deadline: %v", next.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("replacement did not finish")
	}
}

func TestRegistryWaitsForRevocationAlreadyClosing(t *testing.T) {
	r := NewRegistry()
	first, _, err := r.Reserve(1, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := r.Reserve(2, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	firstRelease, secondRelease := make(chan struct{}), make(chan struct{})
	unblockFirst := sync.OnceFunc(func() { close(firstRelease) })
	unblockSecond := sync.OnceFunc(func() { close(secondRelease) })
	defer unblockFirst()
	defer unblockSecond()
	blocked := &blockingTunnelCloser{make(chan struct{}), firstRelease}
	other := &blockingTunnelCloser{make(chan struct{}), secondRelease}
	if !first.Join(blocked) || !second.Join(other) {
		t.Fatal("join failed")
	}
	revoked := make(chan struct{})
	go func() {
		defer close(revoked)
		expectTunnelClose(t, first)
	}()
	expectTunnelSignal(t, blocked.started)
	if _, _, err := r.Reserve(1, 1, nil); !errors.Is(err, ErrTunnelBusy) {
		t.Fatalf("reserve during revocation: %v", err)
	}
	shutdown := make(chan struct{})
	go func() {
		defer close(shutdown)
		expectTunnelClose(t, r)
	}()
	expectTunnelSignal(t, other.started)
	unblockSecond()
	expectTunnelSignal(t, second.done)
	select {
	case <-shutdown:
		t.Fatal("shutdown skipped the transport already closing")
	default:
	}
	unblockFirst()
	expectTunnelSignal(t, revoked)
	expectTunnelSignal(t, shutdown)
}

type failedTunnelCloser struct{ err error }

func (c failedTunnelCloser) Close() error { return c.err }

func TestFailedTunnelCloseKeepsSlotUnavailable(t *testing.T) {
	r := NewRegistry()
	entry, _, err := r.Reserve(1, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	closeErr := errors.New("transport still open")
	if !entry.Join(failedTunnelCloser{closeErr}) {
		t.Fatal("join failed")
	}
	if _, _, err := r.Reserve(1, 1, entry); !errors.Is(err, closeErr) {
		t.Fatalf("replacement returned %v, want close error", err)
	}
	if _, _, err := r.Reserve(1, 1, nil); !errors.Is(err, ErrTunnelBusy) {
		t.Fatalf("reserve after failed close: %v", err)
	}
	if err := r.Close(); !errors.Is(err, closeErr) {
		t.Fatalf("shutdown returned %v, want close error", err)
	}
}
