package hostmetrics

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestAFailedSampleIsNotServedAsCurrentTheMomentItIsRecorded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakes()
		s := f.sampler(240)
		defer s.Start(t.Context())()
		if _, err := s.Snapshot(t.Context()); err != nil {
			t.Fatal(err)
		}
		f.advance(DefaultInterval)
		f.tick <- f.clock()
		synctest.Wait()
		f.mu.Lock()
		f.err = errors.New("proc read failed")
		f.mu.Unlock()
		f.advance(DefaultInterval)
		f.tick <- f.clock()
		synctest.Wait()
		snap, err := s.Snapshot(t.Context())
		if err != nil || !snap.HasDisk || len(snap.History) != 2 {
			t.Fatalf("expected disk and the two successful samples as history, got %+v, error %v", snap, err)
		}
		if snap.HasLatest {
			t.Fatalf("after a failed read, a sample %v old was served as current", f.clock().Sub(snap.Latest.At))
		}
	})
}

func TestAReadThatStartedBeforeTheIdleResetCannotSeedTheNextHistory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakes()
		s := f.sampler(240)
		defer s.Start(t.Context())()
		if _, err := s.Snapshot(t.Context()); err != nil {
			t.Fatal(err)
		}
		release := f.stall()
		defer release()
		f.advance(DefaultInterval)
		f.tick <- f.clock()
		synctest.Wait()
		if f.readCount() != 2 {
			t.Fatalf("expected a blocked periodic read, got %d reads", f.readCount())
		}
		f.advance(DefaultIdle)
		wokeAt := f.clock()
		type result struct {
			snap Snapshot
			err  error
		}
		done := make(chan result, 1)
		go func() {
			snap, err := s.Snapshot(t.Context())
			done <- result{snap, err}
		}()
		synctest.Wait()
		release()
		wake := <-done
		if wake.err != nil {
			t.Fatal(wake.err)
		}
		if len(wake.snap.History) != 1 || wake.snap.History[0].At.Before(wokeAt) {
			t.Fatalf("the first read after idle returned pre-idle history: woke at %v, got %+v", wokeAt, wake.snap.History)
		}
		f.advance(DefaultInterval)
		f.tick <- f.clock()
		synctest.Wait()
		snap, err := s.Snapshot(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(snap.History) != 2 || snap.History[0].At.Before(wokeAt) {
			t.Fatalf("the next read used a pre-idle point: %+v", snap.History)
		}
		if snap.Latest.NetRxPerSec != 100 {
			t.Fatalf("the rate was computed across the idle gap: %+v", snap.Latest)
		}
	})
}

func TestConcurrentSnapshotsShareOneDiskRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakes()
		s := f.sampler(10)
		var reads atomic.Int32
		hold := make(chan struct{})
		defer close(hold)
		s.disk = func(string) (Disk, error) {
			reads.Add(1)
			<-hold
			return Disk{}, nil
		}
		defer s.Start(t.Context())()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{}, 3)
		for range cap(done) {
			go func() { _, _ = s.Snapshot(ctx); done <- struct{}{} }()
		}
		synctest.Wait()
		if n := reads.Load(); n != 1 {
			t.Fatalf("%d disk reads were outstanding, want one", n)
		}
		cancel()
		synctest.Wait()
		if n := len(done); n != cap(done) {
			t.Fatalf("only %d of %d snapshots returned after cancellation", n, cap(done))
		}
	})
}

func TestAnHourPassingDuringTheDiskReadLeavesNoExpiredSample(t *testing.T) {
	for _, tick := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			f := newFakes()
			s := f.sampler(10)
			defer s.Start(t.Context())()
			if _, err := s.Snapshot(t.Context()); err != nil {
				t.Fatal(err)
			}
			hold := make(chan struct{})
			s.disk = func(string) (Disk, error) {
				<-hold
				return Disk{UsedBytes: 30, TotalBytes: 100}, nil
			}
			type result struct {
				snap Snapshot
				err  error
			}
			done := make(chan result, 1)
			go func() {
				snap, err := s.Snapshot(t.Context())
				done <- result{snap, err}
			}()
			synctest.Wait()
			f.advance(HistoryWindow + DefaultInterval)
			if tick {
				f.tick <- f.clock()
				synctest.Wait()
			}
			close(hold)
			got := <-done
			if got.err != nil || !got.snap.HasDisk {
				t.Fatalf("expected the disk, got %+v, error %v", got.snap, got.err)
			}
			if got.snap.HasLatest || len(got.snap.History) != 0 {
				t.Fatalf("an expired sample survived the disk wait (tick %v): %+v", tick, got.snap)
			}
		})
	}
}

func TestASampleOlderThanTheWindowIsDroppedWhenAnotherIsStored(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakes()
		s := f.sampler(240)
		s.idle = 24 * time.Hour
		defer s.Start(t.Context())()
		if _, err := s.Snapshot(t.Context()); err != nil {
			t.Fatal(err)
		}
		f.advance(HistoryWindow + time.Minute)
		f.tick <- f.clock()
		synctest.Wait()
		s.mu.Lock()
		stored := len(s.ring)
		s.mu.Unlock()
		if stored != 1 {
			t.Fatalf("the ring holds %d samples, want only the new one", stored)
		}
	})
}

func TestALoopThatRestsDoesNotLetItsExitStopTheLoopOfARead(t *testing.T) {
	f := newFakes()
	s := f.sampler(10)
	var loops atomic.Int32
	exiting := make(chan struct{})
	var once atomic.Bool
	s.ticker = func(time.Duration) (<-chan time.Time, func()) {
		loops.Add(1)
		return f.tick, func() {
			if once.CompareAndSwap(false, true) {
				_, _ = s.Snapshot(context.Background())
				close(exiting)
			}
		}
	}
	defer s.Start(context.Background())()
	if _, err := s.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.advance(DefaultIdle)
	f.tick <- f.clock()
	<-exiting
	waitFor(t, "the replacement loop", func() bool { return loops.Load() == 2 && s.Active() })
	time.Sleep(50 * time.Millisecond)
	if n := loops.Load(); n != 2 || !s.Active() {
		t.Fatalf("%d loops were started, active %v, want 2 and active: the one read during the exit must leave a single running replacement", n, s.Active())
	}
	reads := f.readCount()
	f.fire(t, 1)
	if f.readCount() <= reads {
		t.Fatal("periodic sampling did not continue after the one request that woke the sampler during the loop's exit")
	}
}

func TestNonPositiveOptionsUseTheDefaultsAndNeverPanic(t *testing.T) {
	for _, v := range []int{0, -1} {
		f := newFakes()
		s := New(Options{Dir: "/data", Read: f.read, Now: f.clock, Disk: func(string) (Disk, error) { return Disk{}, nil },
			Ticker:   func(time.Duration) (<-chan time.Time, func()) { return f.tick, func() {} },
			Interval: time.Duration(v), Idle: time.Duration(v), Capacity: v})
		if s.interval != DefaultInterval || s.idle != DefaultIdle || s.capacity != DefaultCapacity {
			t.Fatalf("option %d: interval %v, idle %v, capacity %d", v, s.interval, s.idle, s.capacity)
		}
		stop := s.Start(context.Background())
		if _, err := s.Snapshot(context.Background()); err != nil {
			t.Fatal(err)
		}
		f.fire(t, 1)
		waitFor(t, "the tick's sample to be stored", func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			return len(s.ring) == 2
		})
		snap, err := s.Snapshot(context.Background())
		if err != nil || len(snap.History) != 2 {
			t.Fatalf("option %d: history %+v, error %v", v, snap.History, err)
		}
		stop()
	}
}

func TestAPeriodicReadThatIsUnsupportedEndsTheLoopAndStartsNoReplacement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakes()
		s := f.sampler(10)
		var loops atomic.Int32
		s.ticker = func(time.Duration) (<-chan time.Time, func()) {
			loops.Add(1)
			return f.tick, func() {}
		}
		defer s.Start(t.Context())()
		if _, err := s.Snapshot(t.Context()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if n := loops.Load(); n != 1 || !s.Active() {
			t.Fatalf("%d loops, active %v after the first read, want 1 and active", n, s.Active())
		}
		f.mu.Lock()
		f.err = ErrUnsupported
		f.mu.Unlock()
		f.advance(DefaultInterval)
		f.tick <- f.clock()
		synctest.Wait()
		if n := loops.Load(); n != 1 || s.Active() {
			t.Fatalf("%d loops, active %v after the periodic read was unsupported, want 1 and inactive", n, s.Active())
		}
		reads := f.readCount()
		snap, err := s.Snapshot(t.Context())
		if err != nil || !snap.HasDisk {
			t.Fatalf("snapshot %+v, error %v", snap, err)
		}
		synctest.Wait()
		if n := loops.Load(); n != 1 || s.Active() || f.readCount() != reads {
			t.Fatalf("a read after that started a loop: %d loops, active %v, reads %d, want %d", n, s.Active(), f.readCount(), reads)
		}
	})
}

func TestAReadThatStalledPastTheWindowStoresNothingExpired(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakes()
		s := f.sampler(240)
		s.idle = 24 * time.Hour
		defer s.Start(t.Context())()
		if _, err := s.Snapshot(t.Context()); err != nil {
			t.Fatal(err)
		}
		release := f.stall()
		defer release()
		f.advance(DefaultInterval)
		f.tick <- f.clock()
		synctest.Wait()
		f.advance(HistoryWindow + 4*time.Minute)
		release()
		synctest.Wait()
		s.mu.Lock()
		stored := append([]Sample(nil), s.ring...)
		s.mu.Unlock()
		if len(stored) != 0 {
			t.Fatalf("the ring holds %d samples older than the window: %+v", len(stored), stored)
		}
	})
}

func TestASampleIsCurrentOnlyWhileStrictlyYoungerThanThreeIntervals(t *testing.T) {
	f := newFakes()
	s := f.sampler(10)
	defer s.Start(context.Background())()
	if _, err := s.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.interval != 15*time.Second {
		t.Fatalf("the interval is %v, the boundary below is written for 15 seconds", s.interval)
	}
	limit := 45 * time.Second
	f.advance(limit - time.Nanosecond)
	for _, c := range []struct {
		step    time.Duration
		current bool
	}{{0, true}, {time.Nanosecond, false}, {time.Nanosecond, false}} {
		f.advance(c.step)
		snap, err := s.Snapshot(context.Background())
		if err != nil || snap.HasLatest != c.current {
			t.Fatalf("a sample %v old: current %v, want %v, error %v", limit-time.Nanosecond+c.step, snap.HasLatest, c.current, err)
		}
	}
}
