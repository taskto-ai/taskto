package nodes

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type tunnelCloser struct{ closed atomic.Int32 }

func (c *tunnelCloser) Close() error { c.closed.Add(1); return nil }

func TestReservationJoin(t *testing.T) {
	r := NewRegistry()
	defer r.Close()
	e, ticket, err := r.Reserve(1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Match(2, ticket) != nil || r.Match(1, ticket+"x") != nil || r.Match(1, "") != nil {
		t.Fatal("accepted wrong node or ticket")
	}
	if r.Match(1, ticket) != e {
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
	if successes.Load() != 1 || r.Match(1, ticket) != nil {
		t.Fatal("slot accepted more than one join")
	}
	if _, _, err := r.Reserve(1, nil); !errors.Is(err, ErrTunnelBusy) {
		t.Fatalf("busy: %v", err)
	}
}

func TestReservationExpiry(t *testing.T) {
	r := NewRegistry()
	r.lifetime = 20 * time.Millisecond
	defer r.Close()
	e, ticket, err := r.Reserve(1, nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-e.done:
	case <-time.After(time.Second):
		t.Fatal("expiry did not clean up")
	}
	if r.Match(1, ticket) != nil || e.Join(&tunnelCloser{}) || r.Current(1) != nil {
		t.Fatal("expired reservation usable")
	}
	if _, _, err := r.Reserve(1, nil); err != nil {
		t.Fatal(err)
	}
}

func TestReservationReplacementAndClose(t *testing.T) {
	r := NewRegistry()
	old, _, err := r.Reserve(1, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := &tunnelCloser{}
	if !old.Join(c) {
		t.Fatal("join failed")
	}
	next, ticket, err := r.Reserve(1, old)
	if err != nil {
		t.Fatal(err)
	}
	if c.closed.Load() != 1 {
		t.Fatal("replacement did not close old connection")
	}
	old.Close()
	if r.Match(1, ticket) != next {
		t.Fatal("old cleanup removed replacement")
	}
	if _, _, err := r.Reserve(1, old); !errors.Is(err, ErrTunnelBusy) {
		t.Fatalf("stale replacement: %v", err)
	}
	c2 := &tunnelCloser{}
	if !next.Join(c2) {
		t.Fatal("join failed")
	}
	next.Close()
	next.Close()
	if c2.closed.Load() != 1 || r.Current(1) != nil {
		t.Fatal("revocation failed")
	}
	r.Close()
	if _, _, err := r.Reserve(2, nil); !errors.Is(err, ErrRefused) {
		t.Fatalf("closed registry: %v", err)
	}
}

func TestRegistryCloseAndCapacity(t *testing.T) {
	r := NewRegistry()
	for i := int64(1); i <= maxTunnelReservations; i++ {
		if _, _, err := r.Reserve(i, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := r.Reserve(maxTunnelReservations+1, nil); !errors.Is(err, ErrTunnelBusy) {
		t.Fatalf("capacity: %v", err)
	}
	r.Close()
	r.Close()
}

func TestConcurrentReplacement(t *testing.T) {
	r := NewRegistry()
	defer r.Close()
	old, _, err := r.Reserve(1, nil)
	if err != nil {
		t.Fatal(err)
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := r.Reserve(1, old); err == nil {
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
	e, _, err := r.Reserve(1, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := &tunnelCloser{}
	if !e.Join(c) {
		t.Fatal("join failed")
	}
	r.Close()
	e.Close()
	if c.closed.Load() != 1 {
		t.Fatal("shutdown did not close connection once")
	}
}
