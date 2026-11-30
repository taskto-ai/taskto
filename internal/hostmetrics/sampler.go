package hostmetrics

import (
	"context"
	"errors"
	"sync"
	"time"
)

const (
	DefaultInterval = 15 * time.Second
	DefaultIdle     = 15 * time.Minute
	DefaultCapacity = 240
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
	UsedBytes  uint64
	TotalBytes uint64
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

	mu          sync.Mutex
	ctx         context.Context
	cancel      context.CancelFunc
	wg          sync.WaitGroup
	running     bool
	unsupported bool
	lastRead    time.Time
	ring        []Sample
	prev        *Reading
	prevAt      time.Time
}

func New(o Options) *Sampler {
	s := &Sampler{dir: o.Dir, read: o.Read, disk: o.Disk, now: o.Now, ticker: o.Ticker,
		interval: o.Interval, idle: o.Idle, capacity: o.Capacity}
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
	if s.interval <= 0 {
		s.interval = DefaultInterval
	}
	if s.idle <= 0 {
		s.idle = DefaultIdle
	}
	if s.capacity <= 0 {
		s.capacity = DefaultCapacity
	}
	return s
}

func (s *Sampler) Start(ctx context.Context) (stop func()) {
	s.mu.Lock()
	s.ctx, s.cancel = context.WithCancel(ctx)
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		cancel := s.cancel
		s.mu.Unlock()
		if cancel != nil {
			cancel()
		}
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

func (s *Sampler) Snapshot(ctx context.Context) (Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	history, started := s.touch()
	if !started {
		return Snapshot{}, ErrNotStarted
	}
	out := Snapshot{History: history}
	if n := len(history); n > 0 {
		out.Latest, out.HasLatest = history[n-1], true
	}
	if s.dir != "" {
		if d, err := s.disk(s.dir); err == nil {
			out.Disk, out.HasDisk = d, true
		}
	}
	if !out.HasLatest && !out.HasDisk {
		return Snapshot{}, ErrUnsupported
	}
	return out, nil
}

func (s *Sampler) touch() ([]Sample, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx == nil {
		return nil, false
	}
	now := s.now()
	if s.running && now.Sub(s.lastRead) >= s.idle {
		s.ring, s.prev = nil, nil
		s.sampleLocked()
	}
	s.lastRead = now
	if !s.running && !s.unsupported && s.ctx.Err() == nil {
		s.sampleLocked()
		if !s.unsupported {
			s.running = true
			s.wg.Add(1)
			go s.run(s.ctx)
		}
	}
	return append([]Sample(nil), s.ring...), true
}

func (s *Sampler) run(ctx context.Context) {
	defer s.wg.Done()
	tick, stopTicker := s.ticker(s.interval)
	defer stopTicker()
	for {
		select {
		case <-ctx.Done():
			s.mu.Lock()
			s.running = false
			s.mu.Unlock()
			return
		case <-tick:
			if !s.sampleOrRest() {
				return
			}
		}
	}
}

func (s *Sampler) sampleOrRest() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.now().Sub(s.lastRead) >= s.idle || s.unsupported {
		s.running = false
		s.ring, s.prev = nil, nil
		return false
	}
	s.sampleLocked()
	if s.unsupported {
		s.running = false
		return false
	}
	return true
}

func (s *Sampler) sampleLocked() {
	at := s.now()
	r, err := s.read()
	if err != nil {
		if errors.Is(err, ErrUnsupported) {
			s.unsupported = true
		}
		s.prev = nil
		return
	}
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
}
