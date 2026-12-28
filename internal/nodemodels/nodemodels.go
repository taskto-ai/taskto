package nodemodels

import (
	"context"
	"errors"
	"sync"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/nodeactivity"
)

type Limits struct {
	Request int64
	Reply   int64
	Event   int
	AtOnce  int
	Waiting int
	Body    time.Duration
	Wait    time.Duration
	First   time.Duration
	Between time.Duration
	Whole   time.Duration
	List    time.Duration
	Check   time.Duration
}

var DefaultLimits = Limits{
	Request: 8 << 20,
	Reply:   8 << 20,
	Event:   256 << 10,
	AtOnce:  2,
	Waiting: 4,
	Body:    2 * time.Minute,
	Wait:    time.Minute,
	First:   10 * time.Minute,
	Between: 2 * time.Minute,
	Whole:   30 * time.Minute,
	List:    30 * time.Second,
	Check:   time.Second,
}

type Config struct {
	Account  cliowner.Account
	Declared func() (declared Declared, on bool, err error)
	Hold     nodeactivity.Holding
	Limits   Limits
}

type Link interface {
	Stopped() <-chan struct{}
	WatchNoGrant() <-chan struct{}
	Done() <-chan struct{}
}

type Models struct {
	cfg     Config
	slots   chan struct{}
	listing chan struct{}
	stop    chan struct{}
	wg      sync.WaitGroup

	mu      sync.Mutex
	open    map[*call]struct{}
	quiet   bool
	stopped bool
}

type call struct {
	cancel context.CancelCauseFunc
	name   string
	since  time.Time
}

func New(cfg Config) (*Models, error) {
	if !cfg.Account.Valid() || cfg.Declared == nil {
		return nil, errors.New("nodemodels: the account and the declared address must be set")
	}
	cfg.Account = cliowner.Account{User: cfg.Account.User, Identity: cfg.Account.Identity}
	if cfg.Limits == (Limits{}) {
		cfg.Limits = DefaultLimits
	}
	return &Models{
		cfg:     cfg,
		slots:   make(chan struct{}, cfg.Limits.AtOnce),
		listing: make(chan struct{}, 1),
		stop:    make(chan struct{}),
		open:    map[*call]struct{}{},
	}, nil
}

func (m *Models) ready() (Declared, error) {
	declared, on, err := m.cfg.Declared()
	if err != nil || !on || !declared.valid() {
		return Declared{}, errOff
	}
	switch m.cfg.Hold.Now() {
	case nodeactivity.Free:
		return declared, nil
	case nodeactivity.Paused:
		return Declared{}, errPaused
	}
	return Declared{}, errUnsafe
}

func (m *Models) still(declared Declared) bool {
	now, on, err := m.cfg.Declared()
	return err == nil && on && now == declared
}

func (m *Models) begin(parent context.Context) (context.Context, *call, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case m.stopped || m.quiet:
		return nil, nil, errClosing
	case len(m.open) >= m.cfg.Limits.AtOnce+m.cfg.Limits.Waiting:
		return nil, nil, errBusy
	}
	ctx, cancel := context.WithCancelCause(parent)
	c := &call{cancel: cancel}
	m.open[c] = struct{}{}
	m.wg.Add(1)
	return ctx, c, nil
}

func (m *Models) finish(c *call) {
	c.cancel(nil)
	m.mu.Lock()
	delete(m.open, c)
	m.mu.Unlock()
	m.wg.Done()
}

func (m *Models) runs(c *call, declared Declared) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c.name, c.since = string(declared.Program), time.Now()
}

func (m *Models) slot(ctx context.Context) (release func(), err error) {
	wait := time.NewTimer(m.cfg.Limits.Wait)
	defer wait.Stop()
	select {
	case m.slots <- struct{}{}:
		return func() { <-m.slots }, nil
	case <-wait.C:
		return nil, errBusy
	case <-ctx.Done():
		return nil, failed(ctx, errClosing)
	}
}

func (m *Models) watch(ctx context.Context, declared Declared, cancel context.CancelCauseFunc) {
	tick := time.NewTicker(m.cfg.Limits.Check)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if !m.still(declared) {
				cancel(errOff)
				return
			}
		}
	}
}

func (m *Models) endAll(why error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for c := range m.open {
		c.cancel(why)
	}
}

func (m *Models) Watch(link Link) {
	grants := link.WatchNoGrant()
	m.wg.Go(func() {
		for {
			select {
			case <-grants:
				m.endAll(errClosing)
			case <-link.Stopped():
				m.endAll(errClosing)
				return
			case <-link.Done():
				return
			case <-m.stop:
				return
			}
		}
	})
}

func (m *Models) Quiesce() (release func(), ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.quiet || len(m.open) > 0 {
		return nil, false
	}
	m.quiet = true
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.quiet = false
	}, true
}

func (m *Models) Activity() []nodeactivity.Item {
	m.mu.Lock()
	defer m.mu.Unlock()
	var running []nodeactivity.Item
	for c := range m.open {
		if c.name != "" {
			running = append(running, nodeactivity.At(nodeactivity.Model, c.name, c.since))
		}
	}
	return running
}

func (m *Models) Close() {
	m.mu.Lock()
	first := !m.stopped
	m.stopped = true
	m.mu.Unlock()
	if first {
		close(m.stop)
	}
	m.endAll(errClosing)
	m.wg.Wait()
}
