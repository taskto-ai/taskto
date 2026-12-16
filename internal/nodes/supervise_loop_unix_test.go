//go:build linux || darwin

package nodes

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

type fakeSuperviseClock struct {
	at     time.Time
	slept  []time.Duration
	onWait func(n int)
}

func (c *fakeSuperviseClock) clock() superviseClock {
	return superviseClock{
		now: func() time.Time { return c.at },
		sleep: func(ctx context.Context, d time.Duration) {
			c.slept = append(c.slept, d)
			if c.onWait != nil {
				c.onWait(len(c.slept))
			}
			if ctx.Err() == nil {
				c.at = c.at.Add(d)
			}
		},
	}
}

func TestTheSupervisorWaitsLongerAfterEachQuickEndAndStopsGrowingAtTheCap(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := &fakeSuperviseClock{at: time.Unix(1000, 0)}
	c.onWait = func(n int) {
		if n == 8 {
			cancel()
		}
	}
	var reported []error
	runs := 0
	err := superviseLoop(ctx, c.clock(), func(err error) { reported = append(reported, err) }, func(context.Context) error {
		runs++
		return errors.New("stopped")
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	want := []time.Duration{1, 2, 4, 8, 16, 30, 30, 30}
	for i := range want {
		want[i] *= time.Second
	}
	if !slices.Equal(c.slept, want) || runs != 8 || len(reported) != 8 {
		t.Fatalf("waits %v, runs %d, reported %d", c.slept, runs, len(reported))
	}
}

func TestARunThatLastedAMinuteStartsTheWaitsOver(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := &fakeSuperviseClock{at: time.Unix(1000, 0)}
	c.onWait = func(n int) {
		if n == 4 {
			cancel()
		}
	}
	runs := 0
	err := superviseLoop(ctx, c.clock(), func(error) {}, func(context.Context) error {
		runs++
		if runs == 3 {
			c.at = c.at.Add(superviseStableRun)
		}
		return errors.New("stopped")
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	want := []time.Duration{time.Second, 2 * time.Second, time.Second, 2 * time.Second}
	if !slices.Equal(c.slept, want) {
		t.Fatalf("waits %v", c.slept)
	}
}

func TestACancelledSupervisorEndsWithoutStartingAnotherRunOrWaiting(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	c := &fakeSuperviseClock{at: time.Unix(1000, 0)}
	runs, reports := 0, 0
	err := superviseLoop(ctx, c.clock(), func(error) { reports++ }, func(context.Context) error {
		runs++
		cancel()
		return errors.New("killed by the cancel")
	})
	if !errors.Is(err, context.Canceled) || runs != 1 || reports != 0 || len(c.slept) != 0 {
		t.Fatalf("err %v, runs %d, reports %d, waits %v", err, runs, reports, c.slept)
	}
}

func TestACancelDuringTheWaitEndsTheSupervisorWithoutAnotherRun(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	c := &fakeSuperviseClock{at: time.Unix(1000, 0)}
	c.onWait = func(int) { cancel() }
	runs := 0
	err := superviseLoop(ctx, c.clock(), func(error) {}, func(context.Context) error {
		runs++
		return errors.New("stopped")
	})
	if !errors.Is(err, context.Canceled) || runs != 1 {
		t.Fatalf("err %v, runs %d", err, runs)
	}
}

func TestTheRealClockWaitsAndHonoursACancel(t *testing.T) {
	clock := realSuperviseClock()
	started := time.Now()
	clock.sleep(t.Context(), 20*time.Millisecond)
	if time.Since(started) < 20*time.Millisecond {
		t.Fatalf("slept %v", time.Since(started))
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	started = time.Now()
	clock.sleep(ctx, time.Hour)
	if time.Since(started) > time.Minute {
		t.Fatal("a cancelled wait went on")
	}
}

func TestAControlSocketThatStopsServingEndsTheSupervisorWithAnError(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stopped := make(chan struct{})
	lost := watchPairControl(ctx, func(context.Context) {}, func() { close(stopped) })
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the loop was not stopped")
	}
	if !lost() {
		t.Fatal("the loss was not reported")
	}
}

func TestAControlSocketClosedByAShutdownIsNotALoss(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	lost := watchPairControl(ctx, func(ctx context.Context) { <-ctx.Done(); close(done) }, func() { t.Error("stopped") })
	cancel()
	<-done
	time.Sleep(20 * time.Millisecond)
	if lost() {
		t.Fatal("a shutdown was reported as a loss")
	}
}

func TestTheSupervisorEndsWithAnErrorWhenItsControlSocketStopsServing(t *testing.T) {
	err := superviseWithControl(t.Context(), func(context.Context) {}, func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})
	if !errors.Is(err, errPairControlLost) {
		t.Fatalf("error %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err = superviseWithControl(ctx, func(ctx context.Context) { <-ctx.Done() }, func(ctx context.Context) error { return ctx.Err() })
	if errors.Is(err, errPairControlLost) || !errors.Is(err, context.Canceled) {
		t.Fatalf("a shutdown was reported as %v", err)
	}
}
