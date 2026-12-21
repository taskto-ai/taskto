package conversations

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/instancelimits"
)

func TestStreamCountsAreTheOpenStreamsAndTheBusiestPersonAgainstTheCap(t *testing.T) {
	s := New(nil, nil)
	if c := s.StreamCounts(); c != (StreamCounts{MaxPerPerson: 16}) {
		t.Fatalf("idle: %+v", c)
	}
	var closers []func()
	open := func(user int64) {
		t.Helper()
		closeStream, err := s.openStream(user)
		if err != nil {
			t.Fatalf("user %d's stream was refused: %v", user, err)
		}
		closers = append(closers, closeStream)
	}
	open(1)
	open(1)
	open(1)
	open(2)
	if c := s.StreamCounts(); c.Open != 4 || c.BusiestPerson != 3 || c.MaxPerPerson != 16 {
		t.Fatalf("busy: %+v", c)
	}
	for _, closeStream := range closers[:3] {
		closeStream()
	}
	if c := s.StreamCounts(); c.Open != 1 || c.BusiestPerson != 1 {
		t.Fatalf("after closing user 1's: %+v", c)
	}
	closers[3]()
	if c := s.StreamCounts(); c.Open != 0 || c.BusiestPerson != 0 {
		t.Fatalf("closed: %+v", c)
	}
}

func TestStreamCountsFollowTheCapThatRefuses(t *testing.T) {
	s := New(nil, nil)
	s.maxStreams = 2
	for range 2 {
		if _, err := s.openStream(1); err != nil {
			t.Fatal("refused under the cap")
		}
	}
	if _, err := s.openStream(1); !errors.Is(err, errUserStreams) {
		t.Fatalf("a stream over the cap was opened: %v", err)
	}
	if c := s.StreamCounts(); c.Open != 2 || c.BusiestPerson != 2 || c.MaxPerPerson != 2 {
		t.Fatalf("%+v", c)
	}
}

func TestInstanceStreamLimitCountsEveryPersonAndHoldsUnderParallelOpens(t *testing.T) {
	s := New(nil, nil)
	limit := instancelimits.NewCounter(instancelimits.Streams)
	limit.SetLimit(5)
	s.UseInstanceStreamLimit(limit)
	var opened, refused atomic.Int64
	var closers sync.Map
	var wg sync.WaitGroup
	for user := range 40 {
		wg.Go(func() {
			closeStream, err := s.openStream(int64(user))
			if err != nil {
				if _, ok := instancelimits.AsFull(err); !ok {
					t.Errorf("user %d: %v", user, err)
				}
				refused.Add(1)
				return
			}
			opened.Add(1)
			closers.Store(user, closeStream)
		})
	}
	wg.Wait()
	if opened.Load() != 5 || refused.Load() != 35 {
		t.Fatalf("opened %d and refused %d, want 5 and 35", opened.Load(), refused.Load())
	}
	limit.SetLimit(2)
	if c := s.StreamCounts(); c.Open != 5 {
		t.Fatalf("lowering the limit cut open streams: %+v", c)
	}
	if _, err := s.openStream(100); err == nil {
		t.Fatal("a stream was opened over the lowered limit")
	}
	closers.Range(func(_, v any) bool {
		v.(func())()
		return true
	})
	if limit.Held() != 0 {
		t.Fatalf("held = %d after closing every stream", limit.Held())
	}
	if _, err := s.openStream(100); err != nil {
		t.Fatalf("a stream was refused with none open: %v", err)
	}
}
