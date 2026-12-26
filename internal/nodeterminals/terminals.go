package nodeterminals

import (
	"crypto/sha256"
	"errors"
	"log/slog"
	"sync"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/nodeactivity"
	"taskto.ai/taskto/internal/shellterm"
)

const checkEvery = 2 * time.Second

type Config struct {
	Account cliowner.Account
	Engine  *shellterm.Engine
	On      func() (bool, error)
	Open    func(folder string) (*shellterm.Folder, error)
	Hold    nodeactivity.Holding
	Now     func() time.Time
	Check   time.Duration
	Wait    time.Duration
}

type Link interface {
	Stopped() <-chan struct{}
	WatchNoGrant() <-chan struct{}
	Done() <-chan struct{}
}

type Terminals struct {
	cfg  Config
	stop chan struct{}
	wg   sync.WaitGroup

	mu       sync.Mutex
	sessions map[string]*session
	opening  int
	round    int
	paused   bool
	closed   bool
}

type session struct {
	terminal *shellterm.Terminal
	kind     string

	mu     sync.Mutex
	asked  moment
	ending bool

	typing sync.Mutex
	seq    int64
	sum    [sha256.Size]byte
	taken  int
}

type moment struct{ awake, wall time.Time }

func at(now time.Time) moment { return moment{awake: now, wall: now.Round(0)} }

func (m moment) since(from moment) time.Duration {
	return max(m.awake.Sub(from.awake), m.wall.Sub(from.wall))
}

func New(cfg Config) (*Terminals, error) {
	if !cfg.Account.Valid() || cfg.Engine == nil || cfg.On == nil || cfg.Open == nil {
		return nil, errors.New("nodeterminals: the account, the engine, the switch and the folders must be set")
	}
	cfg.Account = cliowner.Account{User: cfg.Account.User, Identity: cfg.Account.Identity}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Check <= 0 {
		cfg.Check = checkEvery
	}
	if cfg.Wait <= 0 {
		cfg.Wait = OutputWait
	}
	t := &Terminals{cfg: cfg, stop: make(chan struct{}), sessions: map[string]*session{}}
	t.wg.Go(t.watch)
	return t, nil
}

func (t *Terminals) on() bool {
	on, err := t.cfg.On()
	return err == nil && on
}

func (t *Terminals) watch() {
	tick := time.NewTicker(t.cfg.Check)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			t.check()
		case <-t.stop:
			return
		}
	}
}

func (t *Terminals) check() {
	running := t.running()
	if len(running) == 0 {
		return
	}
	now := at(t.cfg.Now())
	for _, s := range running {
		if s.overdue(now) {
			t.wg.Go(func() { s.terminal.End(EndedLease) })
		}
	}
	if !t.on() {
		slog.Info("nodeterminals: terminals are off on this computer, so the open ones end")
		t.endAll(EndedOff)
	}
}

func (s *session) overdue(now moment) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ending {
		return false
	}
	s.ending = now.since(s.asked) >= Lease
	return s.ending
}

func (s *session) renew(now moment) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ending = s.ending || now.since(s.asked) >= Lease
	if s.ending {
		return false
	}
	s.asked = now
	return true
}

func (t *Terminals) running() []*session {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.runningLocked()
}

func (t *Terminals) runningLocked() []*session {
	var running []*session
	for id, s := range t.sessions {
		select {
		case <-s.terminal.Done():
			if _, kept := t.cfg.Engine.Get(id); !kept {
				delete(t.sessions, id)
			}
		default:
			running = append(running, s)
		}
	}
	return running
}

func (t *Terminals) asked(id string) (*session, error) {
	t.mu.Lock()
	s := t.sessions[id]
	t.mu.Unlock()
	if s == nil {
		return nil, errMissing
	}
	if !s.renew(at(t.cfg.Now())) {
		s.terminal.End(EndedLease)
		return s, shellterm.ErrEnded
	}
	return s, nil
}

func (t *Terminals) begin() (round int, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case t.closed:
		return 0, shellterm.ErrClosed
	case t.paused:
		return 0, errBusy
	}
	t.opening++
	return t.round, nil
}

func (t *Terminals) opened(round int, kind string, terminal *shellterm.Terminal) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.opening--
	if terminal == nil || round != t.round {
		return false
	}
	t.sessions[terminal.ID()] = &session{terminal: terminal, kind: kind, asked: at(t.cfg.Now())}
	return true
}

func (t *Terminals) endAll(reason shellterm.Reason) {
	t.mu.Lock()
	t.round++
	t.mu.Unlock()
	t.cfg.Engine.EndAll(reason)
}

func (t *Terminals) Watch(link Link) {
	grants := link.WatchNoGrant()
	t.wg.Go(func() {
		for {
			select {
			case <-grants:
				t.endAll(EndedNoGrant)
			case <-link.Stopped():
				t.shut(EndedRemoved)
				return
			case <-link.Done():
				return
			case <-t.stop:
				return
			}
		}
	})
}

func (t *Terminals) shut(reason shellterm.Reason) {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	t.endAll(reason)
}

func (t *Terminals) Quiesce() (release func(), ok bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.paused || t.opening > 0 || len(t.runningLocked()) > 0 {
		return nil, false
	}
	t.paused = true
	return func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.paused = false
	}, true
}

func (t *Terminals) Close() {
	t.shut(shellterm.Closed)
	close(t.stop)
	t.wg.Wait()
	t.cfg.Engine.Close()
}

func (t *Terminals) Activity() []nodeactivity.Item {
	var open []nodeactivity.Item
	for _, s := range t.running() {
		open = append(open, nodeactivity.At(nodeactivity.Terminal, s.kind, s.terminal.Opened()))
	}
	return open
}
