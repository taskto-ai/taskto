package shellterm

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"taskto.ai/taskto/internal/ptyio"
)

const (
	HelperArg  = "terminal-run"
	MaxOpen    = 4
	IdleLimit  = 30 * time.Minute
	TotalLimit = 8 * time.Hour
	KeepEnded  = time.Minute

	checkEvery = time.Second
)

var (
	ErrAccount    = errors.New("the account has no usable name, home folder or shell")
	ErrClosed     = errors.New("the terminals are closed")
	ErrCursor     = errors.New("invalid terminal output position")
	ErrEnded      = errors.New("the terminal has ended")
	ErrFolderGone = errors.New("the starting folder is gone")
	ErrInput      = errors.New("invalid terminal input length")
	ErrLimit      = errors.New("too many terminals are open on this computer")
	ErrRoot       = errors.New("refusing to open a terminal as root (docs/agent-safety.md)")
	ErrStart      = errors.New("the terminal did not start")
)

type Account struct {
	Name  string
	Home  string
	Shell string
}

func (a Account) valid() bool {
	return cleanValue(a.Name) && !strings.Contains(a.Name, "/") && cleanPath(a.Home) && cleanPath(a.Shell)
}

func cleanValue(v string) bool { return v != "" && !strings.ContainsAny(v, "\x00\r\n") }

func cleanPath(p string) bool { return cleanValue(p) && filepath.IsAbs(p) && filepath.Clean(p) == p }

type Config struct {
	Exe     string
	Account Account
	Path    string
	Lang    string
	TempDir string
	Scope   string
	Records string
	Shell   func() (string, error)
	Now     func() time.Time
	Check   time.Duration
}

func (c Config) shell() (string, error) {
	if c.Shell == nil {
		return c.Account.Shell, nil
	}
	program, err := c.Shell()
	if err == nil && !cleanPath(program) {
		err = ErrAccount
	}
	return program, err
}

type round struct {
	ctx     context.Context
	cancel  context.CancelFunc
	opening sync.WaitGroup
}

func newRound() *round {
	ctx, cancel := context.WithCancel(context.Background())
	return &round{ctx: ctx, cancel: cancel}
}

type Engine struct {
	cfg   Config
	guard func() error
	wg    sync.WaitGroup

	mu        sync.Mutex
	closed    bool
	round     *round
	open      int
	terminals map[string]*Terminal
	ended     []*Terminal
}

func New(cfg Config) (*Engine, error) {
	if !cleanPath(cfg.Exe) || cfg.Scope != "" && !cleanPath(cfg.Scope) || cfg.Records != "" && !cleanPath(cfg.Records) {
		return nil, errors.New("shellterm: the programs and the records' folder must be absolute paths")
	}
	if !cfg.Account.valid() {
		return nil, ErrAccount
	}
	if err := cfg.checkSystem(); err != nil {
		return nil, err
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Check <= 0 {
		cfg.Check = checkEvery
	}
	return &Engine{cfg: cfg, guard: ordinaryUser, round: newRound(), terminals: map[string]*Terminal{}}, nil
}

func (e *Engine) Open(ctx context.Context, folder *Folder, size ptyio.Size) (*Terminal, error) {
	if !size.Valid() {
		return nil, ptyio.ErrSize
	}
	if folder == nil || folder.dir == nil {
		return nil, ErrFolderGone
	}
	round, err := e.reserve()
	if err != nil {
		return nil, err
	}
	defer round.opening.Done()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(round.ctx, cancel)()
	id := newID()
	p, err := e.start(ctx, id, folder.dir, size)
	if err != nil {
		e.release()
		if round.ctx.Err() != nil {
			return nil, ErrClosed
		}
		return nil, err
	}
	now := at(e.cfg.Now())
	t := &Terminal{
		id: id, engine: e, process: p, opened: now, lastInput: now,
		history: ptyio.NewHistory(), stop: make(chan struct{}), done: make(chan struct{}),
	}
	e.mu.Lock()
	closed := round.ctx.Err() != nil
	if !closed {
		e.terminals[id] = t
	}
	e.wg.Go(t.run)
	e.mu.Unlock()
	if closed {
		t.End(Closed)
		return nil, ErrClosed
	}
	return t, nil
}

func (e *Engine) reserve() (*round, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, ErrClosed
	}
	if e.open >= MaxOpen {
		return nil, ErrLimit
	}
	e.open++
	e.round.opening.Add(1)
	return e.round, nil
}

func (e *Engine) release() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.open--
}

func (e *Engine) retire(t *Terminal) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.open--
	if e.terminals[t.id] != t {
		return
	}
	e.ended = append(e.ended, t)
	if len(e.ended) > MaxOpen {
		delete(e.terminals, e.ended[0].id)
		e.ended = e.ended[1:]
	}
	time.AfterFunc(KeepEnded, func() { e.forget(t) })
}

func (e *Engine) forget(t *Terminal) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i, other := range e.ended {
		if other == t {
			e.ended = append(e.ended[:i:i], e.ended[i+1:]...)
			delete(e.terminals, t.id)
			return
		}
	}
}

func (e *Engine) Get(id string) (*Terminal, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	t, ok := e.terminals[id]
	return t, ok
}

func (e *Engine) Running() []*Terminal {
	e.mu.Lock()
	defer e.mu.Unlock()
	var running []*Terminal
	for _, t := range e.terminals {
		select {
		case <-t.done:
		default:
			running = append(running, t)
		}
	}
	return running
}

func (e *Engine) EndAll(reason Reason) {
	e.mu.Lock()
	ended := e.round
	ended.cancel()
	e.round = newRound()
	terminals := slices.Collect(maps.Values(e.terminals))
	e.mu.Unlock()
	var ending sync.WaitGroup
	for _, t := range terminals {
		ending.Go(func() { t.End(reason) })
	}
	ending.Wait()
	ended.opening.Wait()
}

func (e *Engine) Close() {
	e.mu.Lock()
	e.closed = true
	e.mu.Unlock()
	e.EndAll(Closed)
	e.wg.Wait()
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
