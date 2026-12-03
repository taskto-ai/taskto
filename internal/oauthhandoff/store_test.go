package oauthhandoff

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const verifier = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~"

func TestClaimAndComplete(t *testing.T) {
	s, _ := New(2, time.Minute)
	state, poll, err := s.Start(verifier)
	if err != nil {
		t.Fatal(err)
	}
	if state == poll {
		t.Fatal("state and poll must differ")
	}
	if err := s.Complete(state, []byte("wrong")); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	claim, gotVerifier, err := s.Claim(state)
	if err != nil || gotVerifier != verifier {
		t.Fatal(gotVerifier, err)
	}
	if claim == state || claim == poll {
		t.Fatal("claim must be separate")
	}
	if _, _, err := s.Claim(state); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := s.Consume(poll); !errors.Is(err, ErrPending) {
		t.Fatal(err)
	}
	result := []byte("fixture")
	if err := s.Complete(claim, result); err != nil {
		t.Fatal(err)
	}
	result[0] = 'X'
	if err := s.Complete(claim, result); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	got, err := s.Consume(poll)
	if err != nil || string(got) != "fixture" {
		t.Fatal(string(got), err)
	}
	if _, err := s.Consume(poll); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestConcurrentClaimAndConsume(t *testing.T) {
	s, _ := New(1, time.Minute)
	state, poll, _ := s.Start(verifier)
	var claims, consumed atomic.Int32
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			c, v, err := s.Claim(state)
			if err == nil {
				claims.Add(1)
				if v != verifier {
					t.Error("wrong verifier")
				}
				if err := s.Complete(c, []byte("fixture")); err != nil {
					t.Error(err)
				}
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
	if claims.Load() != 1 || consumed.Load() != 1 {
		t.Fatal(claims.Load(), consumed.Load())
	}
}

func TestExpiryAndCapacity(t *testing.T) {
	s, _ := New(1, time.Minute)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	state, poll, _ := s.Start(verifier)
	if _, _, err := s.Start(verifier); !errors.Is(err, ErrFull) {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if _, _, err := s.Claim(state); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := s.Consume(poll); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	state, poll, _ = s.Start(verifier)
	claim, _, _ := s.Claim(state)
	now = now.Add(time.Minute)
	if err := s.Complete(claim, []byte("fixture")); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := s.Consume(poll); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	state, _, _ = s.Start(verifier)
	claim, _, _ = s.Claim(state)
	now = now.Add(time.Minute)
	s.Cleanup()
	if err := s.Complete(claim, []byte("fixture")); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if len(s.entries) != 0 || len(s.states) != 0 || len(s.claims) != 0 {
		t.Fatal("expired entries retained")
	}
	state, poll, _ = s.Start(verifier)
	claim, _, _ = s.Claim(state)
	if err := s.Complete(claim, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if _, err := s.Consume(poll); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := s.Start(verifier); err != nil {
		t.Fatal(err)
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
	for _, v := range []string{"", strings.Repeat("a", 42), strings.Repeat("a", 129), strings.Repeat("a", 42) + "!"} {
		if _, _, err := s.Start(v); !errors.Is(err, ErrInvalid) {
			t.Fatal(v, err)
		}
	}
	state, poll, err := s.Start(strings.Repeat("a", 128))
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{"", "invalid", state + "a", poll} {
		if _, _, err := s.Claim(input); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
		if err := s.Complete(input, []byte("x")); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
	claim, _, _ := s.Claim(state)
	for _, result := range [][]byte{nil, make([]byte, maxResult+1)} {
		if err := s.Complete(claim, result); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
	if err := s.Complete(claim, make([]byte, maxResult)); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Consume(poll); err != nil || len(got) != maxResult {
		t.Fatal(len(got), err)
	}
}

func TestLookupDoesNotSweepOthers(t *testing.T) {
	s, _ := New(2, time.Minute)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	old, _, _ := s.Start(verifier)
	oldClaim, _, _ := s.Claim(old)
	now = now.Add(time.Second)
	state, poll, _ := s.Start(verifier)
	now = now.Add(time.Minute - time.Second)
	claim, _, err := s.Claim(state)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Complete(claim, []byte("ok")); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Consume(poll); err != nil {
		t.Fatal(err)
	}
	if len(s.entries) != 1 || len(s.claims) != 1 {
		t.Fatal("lookup swept unrelated entry")
	}
	if err = s.Complete(oldClaim, []byte("old")); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestAnUncollectedResultIsDroppedByCleanupWithNoOtherRequest(t *testing.T) {
	s, _ := New(10, time.Minute)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	state, _, _ := s.Start(verifier)
	claim, _, _ := s.Claim(state)
	if err := s.Complete(claim, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute - time.Second)
	s.Cleanup()
	if len(s.entries) != 1 {
		t.Fatal("a live result was dropped")
	}
	now = now.Add(time.Second)
	s.Cleanup()
	if len(s.entries) != 0 || len(s.states) != 0 || len(s.claims) != 0 {
		t.Fatal("an uncollected result was retained past its lifetime")
	}
}

func TestAHandoffExpiresFromTheTimeItWasAdmitted(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s, err := NewWithClock(10, time.Minute, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	admitted := now
	now = now.Add(45 * time.Second)
	state, _, err := s.StartAt(verifier, admitted)
	if err != nil {
		t.Fatal(err)
	}
	now = admitted.Add(time.Minute)
	if _, _, err := s.Claim(state); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a handoff outlived its admission's lifetime: %v", err)
	}
}
