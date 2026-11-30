package hostmetrics

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type fakes struct {
	mu    sync.Mutex
	now   time.Time
	step  uint64
	reads int
	err   error
	tick  chan time.Time
	block chan struct{}
}

func newFakes() *fakes {
	return &fakes{now: time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC), tick: make(chan time.Time)}
}

func (f *fakes) read() (Reading, error) {
	f.mu.Lock()
	f.reads++
	block := f.block
	f.mu.Unlock()
	if block != nil {
		<-block
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return Reading{}, f.err
	}
	f.step++
	return Reading{CPUBusy: f.step * 10, CPUTotal: f.step * 100, MemTotal: 1000, MemAvailable: 400, Load1: 1.5,
		NetRxBytes: f.step * 1500, NetTxBytes: f.step * 300}, nil
}

func (f *fakes) clock() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fakes) advance(d time.Duration) {
	f.mu.Lock()
	f.now = f.now.Add(d)
	f.mu.Unlock()
}

func (f *fakes) readCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
}

func (f *fakes) sampler(capacity int) *Sampler {
	return New(Options{
		Dir:      "/data",
		Read:     f.read,
		Disk:     func(string) (Disk, error) { return Disk{UsedBytes: 30, TotalBytes: 100}, nil },
		Now:      f.clock,
		Ticker:   func(time.Duration) (<-chan time.Time, func()) { return f.tick, func() {} },
		Interval: 15 * time.Second,
		Idle:     15 * time.Minute,
		Capacity: capacity,
	})
}

func (f *fakes) fire(t *testing.T, n int) {
	t.Helper()
	for range n {
		before := f.readCount()
		f.advance(15 * time.Second)
		select {
		case f.tick <- f.clock():
		case <-time.After(5 * time.Second):
			t.Fatal("the sampler is not waiting for a tick")
		}
		waitFor(t, "the tick's sample", func() bool { return f.readCount() > before })
	}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestNothingRunsUntilTheFirstRead(t *testing.T) {
	f := newFakes()
	s := f.sampler(10)
	stop := s.Start(context.Background())
	defer stop()
	time.Sleep(20 * time.Millisecond)
	if f.readCount() != 0 || s.Active() {
		t.Fatalf("reads %d, active %v before any read", f.readCount(), s.Active())
	}
	snap, err := s.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !s.Active() || f.readCount() != 1 || len(snap.History) != 1 || !snap.HasLatest || snap.Latest.HasCPU || snap.Latest.HasNet {
		t.Fatalf("first snapshot %+v, reads %d", snap, f.readCount())
	}
	if snap.Latest.MemUsedBytes != 600 || snap.Latest.MemTotalBytes != 1000 || snap.Latest.Load1 != 1.5 {
		t.Fatalf("latest %+v", snap.Latest)
	}
	if !snap.HasDisk || snap.Disk.UsedBytes != 30 {
		t.Fatalf("disk %+v", snap.Disk)
	}
}

func TestRatesComeFromTheDifferenceBetweenTwoSamples(t *testing.T) {
	f := newFakes()
	s := f.sampler(10)
	defer s.Start(context.Background())()
	if _, err := s.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.fire(t, 1)
	snap, _ := s.Snapshot(context.Background())
	latest := snap.Latest
	if !latest.HasCPU || latest.CPUPercent != 10 || !latest.HasNet || latest.NetRxPerSec != 100 || latest.NetTxPerSec != 20 {
		t.Fatalf("latest %+v", latest)
	}
}

func TestTheRingKeepsOnlyTheLatestSamples(t *testing.T) {
	f := newFakes()
	s := f.sampler(DefaultCapacity)
	defer s.Start(context.Background())()
	if _, err := s.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	for range DefaultCapacity + 30 {
		f.fire(t, 1)
		if _, err := s.Snapshot(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	snap, _ := s.Snapshot(context.Background())
	if len(snap.History) != DefaultCapacity {
		t.Fatalf("history holds %d samples, want %d", len(snap.History), DefaultCapacity)
	}
	for i := 1; i < len(snap.History); i++ {
		if !snap.History[i].At.After(snap.History[i-1].At) {
			t.Fatalf("history is not in time order at %d", i)
		}
	}
	if !snap.History[0].At.After(f.clock().Add(-61 * time.Minute)) {
		t.Fatal("the ring kept a sample older than an hour")
	}
}

func TestAReadAfterTheSamplerRestedStartsAFreshHistory(t *testing.T) {
	f := newFakes()
	s := f.sampler(10)
	defer s.Start(context.Background())()
	if _, err := s.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.fire(t, 3)
	f.advance(16 * time.Minute)
	f.tick <- f.clock()
	waitFor(t, "the sampler to rest", func() bool { return !s.Active() })
	reads := f.readCount()
	time.Sleep(20 * time.Millisecond)
	if f.readCount() != reads {
		t.Fatal("a resting sampler kept reading")
	}
	snap, err := s.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !s.Active() || len(snap.History) != 1 || snap.Latest.HasCPU {
		t.Fatalf("after waking: active %v, history %d, latest %+v", s.Active(), len(snap.History), snap.Latest)
	}
}

func TestAReadAfterTheIdleLimitButBeforeTheNextTickDoesNotGetTheOldHistory(t *testing.T) {
	f := newFakes()
	s := f.sampler(10)
	defer s.Start(context.Background())()
	if _, err := s.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.fire(t, 3)
	f.advance(16 * time.Minute)
	snap, err := s.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.History) != 1 || snap.Latest.HasCPU || snap.Latest.HasNet {
		t.Fatalf("a read after the idle limit got %d samples, latest %+v", len(snap.History), snap.Latest)
	}
	f.fire(t, 1)
	after, _ := s.Snapshot(context.Background())
	if len(after.History) != 2 || !after.Latest.HasCPU || after.Latest.NetRxPerSec != 100 {
		t.Fatalf("the next tick: %d samples, latest %+v", len(after.History), after.Latest)
	}
}

func TestAReadKeepsTheSamplerAwake(t *testing.T) {
	f := newFakes()
	s := f.sampler(10)
	defer s.Start(context.Background())()
	if _, err := s.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		f.advance(10 * time.Minute)
		if _, err := s.Snapshot(context.Background()); err != nil {
			t.Fatal(err)
		}
		f.fire(t, 1)
	}
	if !s.Active() {
		t.Fatal("the sampler rested although it was read every ten minutes")
	}
}

func TestAFailedReadLeavesNoRateAcrossTheGap(t *testing.T) {
	f := newFakes()
	s := f.sampler(10)
	defer s.Start(context.Background())()
	if _, err := s.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.err = errors.New("proc is gone")
	f.mu.Unlock()
	f.fire(t, 1)
	f.mu.Lock()
	f.err = nil
	f.mu.Unlock()
	f.fire(t, 1)
	snap, _ := s.Snapshot(context.Background())
	if snap.Latest.HasCPU || snap.Latest.HasNet {
		t.Fatalf("a rate was computed across a failed read: %+v", snap.Latest)
	}
}

func TestWhereTheSystemIsUnsupportedOnlyTheDiskIsGivenAndNothingRuns(t *testing.T) {
	f := newFakes()
	f.err = ErrUnsupported
	s := f.sampler(10)
	defer s.Start(context.Background())()
	snap, err := s.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snap.HasLatest || len(snap.History) != 0 || !snap.HasDisk {
		t.Fatalf("snapshot %+v", snap)
	}
	if s.Active() {
		t.Fatal("an unsupported system started a loop")
	}
	if _, err := s.Snapshot(context.Background()); err != nil || f.readCount() != 1 {
		t.Fatalf("second snapshot: %v, reads %d", err, f.readCount())
	}
}

func TestWithNeitherProcNorDiskThereIsNothingToGive(t *testing.T) {
	f := newFakes()
	f.err = ErrUnsupported
	s := f.sampler(10)
	s.disk = func(string) (Disk, error) { return Disk{}, ErrUnsupported }
	defer s.Start(context.Background())()
	if _, err := s.Snapshot(context.Background()); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("error %v", err)
	}
}

func TestASamplerThatWasNotStartedGivesNothing(t *testing.T) {
	f := newFakes()
	s := f.sampler(10)
	if _, err := s.Snapshot(context.Background()); !errors.Is(err, ErrNotStarted) {
		t.Fatalf("error %v", err)
	}
	if f.readCount() != 0 {
		t.Fatal("it read without being started")
	}
}

func TestStoppingEndsTheLoopAndLaterReadsStartNothing(t *testing.T) {
	f := newFakes()
	s := f.sampler(10)
	stop := s.Start(context.Background())
	if _, err := s.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	stop()
	if s.Active() {
		t.Fatal("still active after stop")
	}
	reads := f.readCount()
	if _, err := s.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.Active() || f.readCount() != reads {
		t.Fatal("a read after stop started the loop again")
	}
}

func TestACancelledContextGivesNothing(t *testing.T) {
	f := newFakes()
	s := f.sampler(10)
	defer s.Start(context.Background())()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Snapshot(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v", err)
	}
	if f.readCount() != 0 {
		t.Fatal("it read for a cancelled request")
	}
}

func (f *fakes) stall() (release func()) {
	ch := make(chan struct{})
	f.mu.Lock()
	f.block = ch
	f.mu.Unlock()
	var once sync.Once
	return func() { once.Do(func() { close(ch) }) }
}

func returns(t *testing.T, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { fn(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not return", what)
	}
}

func TestAStalledProcReadDoesNotHoldACancelledRequestAndOnlyOneReadIsOutstanding(t *testing.T) {
	f := newFakes()
	release := f.stall()
	defer release()
	s := f.sampler(10)
	defer s.Start(context.Background())()
	ctx, cancel := context.WithCancel(context.Background())
	errs := make(chan error, 3)
	for range 3 {
		go func() { _, err := s.Snapshot(ctx); errs <- err }()
	}
	waitFor(t, "the read to start", func() bool { return f.readCount() == 1 })
	cancel()
	for range 3 {
		returns(t, "a cancelled snapshot", func() {
			if err := <-errs; !errors.Is(err, context.Canceled) {
				t.Errorf("error %v", err)
			}
		})
	}
	if n := f.readCount(); n != 1 {
		t.Fatalf("%d reads were outstanding during the stall", n)
	}
}

func TestAStalledProcReadInTheLoopDoesNotBlockStopping(t *testing.T) {
	f := newFakes()
	s := f.sampler(10)
	stop := s.Start(context.Background())
	if _, err := s.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	release := f.stall()
	defer release()
	before := f.readCount()
	f.advance(15 * time.Second)
	f.tick <- f.clock()
	waitFor(t, "the tick's read to start", func() bool { return f.readCount() > before })
	returns(t, "stop", stop)
	returns(t, "a snapshot while the read is stalled", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		_, _ = s.Snapshot(ctx)
	})
}

func TestAStalledDiskReadDoesNotHoldACancelledRequest(t *testing.T) {
	f := newFakes()
	s := f.sampler(10)
	hold := make(chan struct{})
	defer close(hold)
	s.disk = func(string) (Disk, error) { <-hold; return Disk{}, nil }
	defer s.Start(context.Background())()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	returns(t, "a snapshot with a stalled disk", func() {
		snap, err := s.Snapshot(ctx)
		if err != nil || snap.HasDisk || !snap.HasLatest {
			t.Errorf("snapshot %+v, error %v", snap, err)
		}
	})
}

func TestAFailedSampleIsNotServedAsCurrentAndHistoryIsAtMostAnHourOld(t *testing.T) {
	f := newFakes()
	s := f.sampler(240)
	defer s.Start(context.Background())()
	if _, err := s.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.fire(t, 1)
	f.mu.Lock()
	f.err = errors.New("proc is gone")
	f.mu.Unlock()
	var snap Snapshot
	var err error
	for range 8 {
		f.advance(10 * time.Minute)
		snap, err = s.Snapshot(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		f.fire(t, 1)
	}
	if snap.HasLatest {
		t.Fatalf("a reading %v old was served as current", f.clock().Sub(snap.Latest.At))
	}
	if !snap.HasDisk {
		t.Fatal("the disk is read on its own and should still be given")
	}
	for _, sample := range snap.History {
		if f.clock().Sub(sample.At) > HistoryWindow {
			t.Fatalf("history holds a sample %v old", f.clock().Sub(sample.At))
		}
	}
}
