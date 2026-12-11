package hostmetrics

import (
	"cmp"
	"context"
	"errors"
	"sort"
	"sync"
	"time"
)

const (
	DefaultInterval = 15 * time.Second
	DefaultIdle     = 15 * time.Minute
	DefaultCapacity = 240
	HistoryWindow   = time.Hour
	staleIntervals  = 3
)

var ErrNotStarted = errors.New("the host metrics sampler is not started")

type Sample struct {
	At            time.Time
	MemUsedBytes  uint64
	MemTotalBytes uint64
	Load1         float64
	HasCPU        bool
	CPUPercent    float64
	HasNet        bool
	NetRxPerSec   float64
	NetTxPerSec   float64
}

type Disk struct {
	UsedBytes      uint64
	FreeBytes      uint64
	AvailableBytes uint64
	TotalBytes     uint64
	HasAvailable   bool
}

type Snapshot struct {
	Latest    Sample
	HasLatest bool
	History   []Sample
	Disk      Disk
	HasDisk   bool
}

type Options struct {
	Dir      string
	Read     ReadFunc
	Disk     func(dir string) (Disk, error)
	Now      func() time.Time
	Ticker   func(time.Duration) (<-chan time.Time, func())
	Interval time.Duration
	Idle     time.Duration
	Capacity int
}

type Sampler struct {
	dir      string
	read     ReadFunc
	disk     func(string) (Disk, error)
	now      func() time.Time
	ticker   func(time.Duration) (<-chan time.Time, func())
	interval time.Duration
	idle     time.Duration
	capacity int

	readFlight flight[uint64]
	diskFlight flight[Disk]

	mu          sync.Mutex
	ctx         context.Context
	cancel      context.CancelFunc
	wg          sync.WaitGroup
	running     bool
	unsupported bool
	lastRead    time.Time
	gen         uint64
	failed      bool
	ring        []Sample
	prev        *Reading
	prevAt      time.Time
}

func New(o Options) *Sampler {
	s := &Sampler{dir: o.Dir, read: o.Read, disk: o.Disk, now: o.Now, ticker: o.Ticker,
		interval: cmp.Or(max(o.Interval, 0), DefaultInterval), idle: cmp.Or(max(o.Idle, 0), DefaultIdle), capacity: cmp.Or(max(o.Capacity, 0), DefaultCapacity)}
	if s.read == nil {
		s.read = systemReading
	}
	if s.disk == nil {
		s.disk = statDisk
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.ticker == nil {
		s.ticker = func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(d)
			return t.C, t.Stop
		}
	}
	return s
}

func (s *Sampler) Start(ctx context.Context) (stop func()) {
	s.mu.Lock()
	s.ctx, s.cancel = context.WithCancel(ctx)
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		if s.cancel != nil {
			s.cancel()
		}
		s.mu.Unlock()
		s.wg.Wait()
	}
}

func (s *Sampler) Source() func(context.Context) (Snapshot, error) {
	if s == nil {
		return nil
	}
	return s.Snapshot
}

func (s *Sampler) Active() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

func (s *Sampler) Disk(ctx context.Context) (Disk, error) {
	if s == nil || s.dir == "" {
		return Disk{}, ErrUnsupported
	}
	if err := ctx.Err(); err != nil {
		return Disk{}, err
	}
	return s.diskFlight.do(ctx, func() (Disk, error) { return s.disk(s.dir) })
}

func (s *Sampler) Snapshot(ctx context.Context) (Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	started, err := s.touch(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	if !started {
		return Snapshot{}, ErrNotStarted
	}
	var out Snapshot
	if s.dir != "" {
		if d, err := s.diskFlight.do(ctx, func() (Disk, error) { return s.disk(s.dir) }); err == nil {
			out.Disk, out.HasDisk = d, true
		}
	}
	s.mu.Lock()
	history, lastOK := append([]Sample(nil), s.ring...), !s.failed
	s.mu.Unlock()
	now := s.now()
	out.History = recent(history, now.Add(-HistoryWindow))
	if n := len(history); lastOK && n > 0 && now.Sub(history[n-1].At) < staleIntervals*s.interval {
		out.Latest, out.HasLatest = history[n-1], true
	}
	if !out.HasLatest && !out.HasDisk {
		return Snapshot{}, ErrUnsupported
	}
	return out, nil
}

func recent(history []Sample, since time.Time) []Sample {
	return history[sort.Search(len(history), func(i int) bool { return !history[i].At.Before(since) }):]
}

func (s *Sampler) resetLocked() {
	s.ring, s.prev, s.failed = nil, nil, false
	s.gen++
}

func (s *Sampler) touch(ctx context.Context) (bool, error) {
	s.mu.Lock()
	if s.ctx == nil {
		s.mu.Unlock()
		return false, nil
	}
	now := s.now()
	woke := s.running && now.Sub(s.lastRead) >= s.idle
	if woke {
		s.resetLocked()
	}
	s.lastRead = now
	starting := !s.running && !s.unsupported && s.ctx.Err() == nil
	s.mu.Unlock()
	if woke || starting {
		if err := s.sample(ctx); err != nil {
			return true, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if starting && !s.running && !s.unsupported && s.ctx.Err() == nil {
		s.running = true
		s.wg.Add(1)
		go s.run(s.ctx)
	}
	return true, nil
}

func (s *Sampler) run(ctx context.Context) {
	defer s.wg.Done()
	tick, stopTicker := s.ticker(s.interval)
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.running = ctx.Err() == nil && !s.unsupported && s.now().Sub(s.lastRead) < s.idle
		if s.running {
			s.wg.Add(1)
			go s.run(ctx)
		}
	}()
	defer stopTicker()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick:
			if !s.sampleOrRest(ctx) {
				return
			}
		}
	}
}

func (s *Sampler) sampleOrRest(ctx context.Context) bool {
	s.mu.Lock()
	if s.now().Sub(s.lastRead) >= s.idle || s.unsupported {
		s.resetLocked()
		s.mu.Unlock()
		return false
	}
	s.mu.Unlock()
	err := s.sample(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	return err == nil && !s.unsupported
}

func (s *Sampler) sample(ctx context.Context) error {
	s.mu.Lock()
	want := s.gen
	s.mu.Unlock()
	for {
		got, err := s.readFlight.do(ctx, func() (uint64, error) {
			s.mu.Lock()
			gen := s.gen
			s.mu.Unlock()
			at := s.now()
			r, err := s.read()
			s.record(gen, at, r, err)
			return gen, nil
		})
		if err != nil || got >= want {
			return err
		}
	}
}

func (s *Sampler) record(gen uint64, at time.Time, r Reading, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if errors.Is(err, ErrUnsupported) {
		s.unsupported = true
	}
	if gen != s.gen {
		return
	}
	s.failed = err != nil
	if err != nil {
		s.prev = nil
		return
	}
	s.appendLocked(at, r)
}

func (s *Sampler) appendLocked(at time.Time, r Reading) {
	sample := Sample{At: at, MemUsedBytes: r.MemTotal - r.MemAvailable, MemTotalBytes: r.MemTotal, Load1: r.Load1}
	if s.prev != nil {
		seconds := at.Sub(s.prevAt).Seconds()
		sample.CPUPercent, sample.HasCPU = cpuPercent(*s.prev, r)
		rx, okRx := perSecond(s.prev.NetRxBytes, r.NetRxBytes, seconds)
		tx, okTx := perSecond(s.prev.NetTxBytes, r.NetTxBytes, seconds)
		if okRx && okTx {
			sample.NetRxPerSec, sample.NetTxPerSec, sample.HasNet = rx, tx, true
		}
	}
	s.prev, s.prevAt = &r, at
	s.ring = append(s.ring, sample)
	if over := len(s.ring) - s.capacity; over > 0 {
		s.ring = append([]Sample(nil), s.ring[over:]...)
	}
	s.ring = recent(s.ring, s.now().Add(-HistoryWindow))
}

type flight[T any] struct {
	mu  sync.Mutex
	cur *flightCall[T]
}

type flightCall[T any] struct {
	done chan struct{}
	val  T
	err  error
}

func (f *flight[T]) do(ctx context.Context, fn func() (T, error)) (T, error) {
	f.mu.Lock()
	c := f.cur
	if c == nil {
		c = &flightCall[T]{done: make(chan struct{})}
		f.cur = c
		go func() {
			c.val, c.err = fn()
			f.mu.Lock()
			f.cur = nil
			f.mu.Unlock()
			close(c.done)
		}()
	}
	f.mu.Unlock()
	select {
	case <-c.done:
		return c.val, c.err
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}
