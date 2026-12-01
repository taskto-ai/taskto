package oauthhandoff

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestHandoff(t *testing.T) {
	s, err := New(2, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	state, poll, err := s.Start()
	if err != nil {
		t.Fatal(err)
	}
	if state == poll {
		t.Fatal("secrets must differ")
	}
	if _, err := s.Consume(poll); !errors.Is(err, ErrPending) {
		t.Fatal(err)
	}
	if err := s.Complete(poll, []byte("wrong")); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	result := []byte("fixture result")
	if err := s.Complete(state, result); err != nil {
		t.Fatal(err)
	}
	result[0] = 'X'
	if err := s.Complete(state, result); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	got, err := s.Consume(poll)
	if err != nil || string(got) != "fixture result" {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := s.Consume(poll); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestExpiryAndCleanup(t *testing.T) {
	s, _ := New(1, time.Minute)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	state, poll, _ := s.Start()
	if _, _, err := s.Start(); !errors.Is(err, ErrFull) {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if err := s.Complete(state, []byte("fixture")); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := s.Consume(poll); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	state, poll, err := s.Start()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Complete(state, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	s.Cleanup()
	if _, err := s.Consume(poll); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if len(s.entries) != 0 || len(s.states) != 0 {
		t.Fatal("expired entries retained")
	}
	if _, _, err := s.Start(); err != nil {
		t.Fatal(err)
	}
}

func TestCompleteAndConsumeCheckOnlyTheirEntry(t *testing.T) {
	s, err := New(2, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	expiredState, expiredPoll, err := s.Start()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Complete(expiredState, []byte("expired")); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	state, poll, err := s.Start()
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute - time.Second)
	if err := s.Complete(state, []byte("valid")); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Consume(poll); err != nil || string(got) != "valid" {
		t.Fatalf("consume live result: %q, %v", got, err)
	}
	if len(s.entries) != 1 {
		t.Fatal("completing or polling swept an unrelated entry")
	}
	if got, err := s.Consume(expiredPoll); !errors.Is(err, ErrInvalid) || got != nil {
		t.Fatalf("consume expired result: %q, %v", got, err)
	}
	if len(s.entries) != 0 || len(s.states) != 0 {
		t.Fatal("expired entry retained after lookup")
	}
}

func TestConcurrentCompletionAndConsumption(t *testing.T) {
	s, _ := New(1, time.Minute)
	state, poll, _ := s.Start()
	var completed, consumed atomic.Int32
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			if s.Complete(state, []byte("fixture")) == nil {
				completed.Add(1)
			}
		})
	}
	wg.Wait()
	for range 50 {
		wg.Go(func() {
			if _, err := s.Consume(poll); err == nil {
				consumed.Add(1)
			}
		})
	}
	wg.Wait()
	if completed.Load() != 1 || consumed.Load() != 1 {
		t.Fatalf("completed %d consumed %d", completed.Load(), consumed.Load())
	}
}

func TestBounds(t *testing.T) {
	for _, tc := range []struct {
		capacity int
		lifetime time.Duration
	}{{0, time.Minute}, {100001, time.Minute}, {1, 0}, {1, maxLifetime + 1}} {
		if _, err := New(tc.capacity, tc.lifetime); !errors.Is(err, ErrInvalid) {
			t.Fatal(tc, err)
		}
	}
	s, _ := New(1, time.Minute)
	state, poll, _ := s.Start()
	for _, input := range []string{"", "invalid", state + "a"} {
		if err := s.Complete(input, []byte("fixture")); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
		if _, err := s.Consume(input); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
	for _, result := range [][]byte{nil, make([]byte, maxResult+1)} {
		if err := s.Complete(state, result); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
	if err := s.Complete(state, make([]byte, maxResult)); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Consume(poll); err != nil || len(got) != maxResult {
		t.Fatal(len(got), err)
	}
}
