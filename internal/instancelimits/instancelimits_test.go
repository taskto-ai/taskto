package instancelimits

import (
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/apierr"
)

func TestOffByDefaultStillCounts(t *testing.T) {
	c := NewCounter(Turns)
	var releases []func()
	for range 50 {
		release, err := c.Acquire()
		if err != nil {
			t.Fatalf("no limit is set, got %v", err)
		}
		releases = append(releases, release)
	}
	if c.Held() != 50 {
		t.Fatalf("held = %d, want 50", c.Held())
	}
	for _, release := range releases {
		release()
	}
	if c.Held() != 0 {
		t.Fatalf("held = %d after every release", c.Held())
	}
}

func TestLimitHoldsUnderParallelRequests(t *testing.T) {
	c := NewCounter(Turns)
	c.SetLimit(7)
	var admitted, refused atomic.Int64
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 200 {
		wg.Go(func() {
			<-start
			if _, err := c.Acquire(); err != nil {
				full, ok := AsFull(err)
				if !ok || full.Limit != 7 {
					t.Errorf("refusal = %v", err)
				}
				refused.Add(1)
				return
			}
			admitted.Add(1)
		})
	}
	close(start)
	wg.Wait()
	if admitted.Load() != 7 || refused.Load() != 193 {
		t.Fatalf("admitted %d and refused %d, want 7 and 193", admitted.Load(), refused.Load())
	}
	if c.Held() != 7 {
		t.Fatalf("held = %d, want 7", c.Held())
	}
}

func TestLoweringTheLimitNeverCutsRunningWork(t *testing.T) {
	c := NewCounter(Streams)
	c.SetLimit(10)
	var releases []func()
	for range 10 {
		release, err := c.Acquire()
		if err != nil {
			t.Fatal(err)
		}
		releases = append(releases, release)
	}
	c.SetLimit(3)
	if c.Held() != 10 {
		t.Fatalf("lowering the limit changed what is held: %d", c.Held())
	}
	if _, err := c.Acquire(); err == nil {
		t.Fatal("a new one was admitted over the lowered limit")
	}
	for _, release := range releases[:8] {
		release()
	}
	if _, err := c.Acquire(); err != nil {
		t.Fatalf("2 held is under the lowered limit of 3: %v", err)
	}
}

func TestReleaseIsIdempotent(t *testing.T) {
	c := NewCounter(Turns)
	c.SetLimit(1)
	release, err := c.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	release()
	release()
	if c.Held() != 0 {
		t.Fatalf("held = %d", c.Held())
	}
	if _, err := c.Acquire(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Acquire(); err == nil {
		t.Fatal("a double release freed a second slot")
	}
}

func TestForceTakesASlotPastTheLimit(t *testing.T) {
	c := NewCounter(Turns)
	c.SetLimit(1)
	if _, err := c.Acquire(); err != nil {
		t.Fatal(err)
	}
	release := c.Force()
	if c.Held() != 2 {
		t.Fatalf("held = %d, want 2", c.Held())
	}
	release()
	if c.Held() != 1 {
		t.Fatalf("held = %d, want 1", c.Held())
	}
}

func TestNilCounterAdmitsEverything(t *testing.T) {
	var c *Counter
	release, err := c.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	release()
	c.SetLimit(3)
	c.Force()()
	if c.Limit() != 0 || c.Held() != 0 {
		t.Fatal("a nil counter keeps no state")
	}
}

func TestRefusalIsACodedTooManyRequests(t *testing.T) {
	for resource, code := range map[Resource]apierr.Code{Turns: apierr.CodeInstanceTurnsBusy, Streams: apierr.CodeInstanceStreamsFull} {
		c := NewCounter(resource)
		c.SetLimit(1)
		if _, err := c.Acquire(); err != nil {
			t.Fatal(err)
		}
		_, err := c.Acquire()
		full, ok := AsFull(fmt.Errorf("wrapped: %w", err))
		if !ok {
			t.Fatalf("%s: %v is not a full error", resource, err)
		}
		api := full.API()
		if api.Status != http.StatusTooManyRequests || api.Code != code || api.Params["max"] != 1 {
			t.Fatalf("%s: answer = %+v", resource, api)
		}
	}
	if _, ok := AsFull(errors.New("other")); ok {
		t.Fatal("an unrelated error is not a full error")
	}
}
