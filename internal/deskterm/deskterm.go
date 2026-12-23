package deskterm

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
)

type Reason string

const (
	Exited         Reason = "exited"
	Closed         Reason = "closed"
	Idle           Reason = "idle"
	Expired        Reason = "expired"
	Lost           Reason = "lost"
	Off            Reason = "off"
	Lease          Reason = "lease"
	NoGrant        Reason = "no_grant"
	Removed        Reason = "removed"
	SignedOut      Reason = "signed_out"
	TurnedOff      Reason = "turned_off"
	AccessLost     Reason = "access_lost"
	AnotherAccount Reason = "another_account"
	ServerStopped  Reason = "server_stopped"
	NotStarted     Reason = "not_started"
	Unconfirmed    Reason = "unconfirmed"
	Failed         Reason = "failed"
)

func Reasons() []Reason {
	return []Reason{Exited, Closed, Idle, Expired, Lost, Off, Lease, NoGrant, Removed, SignedOut, TurnedOff, AccessLost,
		AnotherAccount, ServerStopped, NotStarted, Unconfirmed, Failed}
}

const (
	Chunk   = 32 << 10
	maxSide = 1000

	defaultEvery     = time.Second
	defaultStartWait = 10 * time.Second
	defaultCloseWait = 5 * time.Second
	defaultDrainWait = 5 * time.Second
	recordWait       = 30 * time.Second
	lastRecordWait   = 5 * time.Second
	lastStartWait    = 3 * time.Second
	proofsPerPerson  = 32
)

var (
	ErrEnded  = errors.New("the terminal has ended")
	ErrCursor = errors.New("that place in the output does not exist")
	ErrSize   = errors.New("a terminal has 1 to 1000 columns and rows")
	ErrLimit  = errors.New("too many terminals are open")
	ErrLogin  = errors.New("the login has ended")
	ErrAccess = errors.New("this terminal is not allowed any more")
	ErrStop   = errors.New("the server is stopping")
)

type Size struct{ Cols, Rows uint16 }

func (s Size) Valid() bool {
	return s.Cols >= 1 && s.Cols <= maxSide && s.Rows >= 1 && s.Rows <= maxSide
}

type Shell interface {
	Done() <-chan struct{}
	Reason() Reason
	Read(ctx context.Context, after int64) (start int64, data []byte, err error)
	Input(ctx context.Context, data []byte) error
	Resize(ctx context.Context, size Size) error
	Close(ctx context.Context, reason Reason) error
}

type Owner struct {
	User   int64
	Login  string
	Target int64
}

type Access func(ctx context.Context) (Reason, error)

type Request struct {
	Owner  Owner
	Kind   string
	Label  string
	Watch  func(ctx context.Context, every time.Duration) (context.Context, context.CancelFunc)
	Access Access
	Record func() error
	Start  func(ctx context.Context) (string, Shell, error)
	Ended  func(ctx context.Context, reason Reason, minutes int64)
	After  func(ctx context.Context)
}

type Info struct {
	ID     string
	Kind   string
	Label  string
	Login  string
	Opened time.Time
}

type Options struct {
	PerTarget, PerPerson int

	Every, StartWait, CloseWait, DrainWait time.Duration

	Now func() time.Time
}

type Hub struct {
	opts Options
	ctx  context.Context
	end  context.CancelCauseFunc
	wg   sync.WaitGroup

	mu     sync.Mutex
	closed bool
	open   map[*terminal]struct{}
	proofs map[int64][]Owner
}

type terminal struct {
	req    Request
	id     string
	shell  Shell
	ctx    context.Context
	end    context.CancelCauseFunc
	unhook context.CancelFunc
	opened time.Time
	detach context.CancelFunc
	reason Reason
	over   chan struct{}
	done   chan struct{}
}

type ending struct{ reason Reason }

func (e ending) Error() string { return "terminal: " + string(e.reason) }

func New(o Options) *Hub {
	for _, d := range []struct {
		value *time.Duration
		usual time.Duration
	}{{&o.Every, defaultEvery}, {&o.StartWait, defaultStartWait}, {&o.CloseWait, defaultCloseWait}, {&o.DrainWait, defaultDrainWait}} {
		if *d.value <= 0 {
			*d.value = d.usual
		}
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	ctx, end := context.WithCancelCause(context.Background())
	return &Hub{opts: o, ctx: ctx, end: end, open: map[*terminal]struct{}{}, proofs: map[int64][]Owner{}}
}

func (h *Hub) Prove(o Owner) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if slices.Contains(h.proofs[o.User], o) {
		return
	}
	kept := append(h.proofs[o.User], o)
	h.proofs[o.User] = slices.Clone(kept[max(0, len(kept)-proofsPerPerson):])
}

func (h *Hub) Proved(o Owner) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return o.Login != "" && slices.Contains(h.proofs[o.User], o)
}

func (h *Hub) Forget(user, target int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.proofs[user] = slices.DeleteFunc(h.proofs[user], func(o Owner) bool { return o.Target == target })
	if len(h.proofs[user]) == 0 {
		delete(h.proofs, user)
	}
}

func (h *Hub) reserve(req Request) (*terminal, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, ErrStop
	}
	target, person := 0, 0
	for t := range h.open {
		if t.req.Owner.Target == req.Owner.Target {
			target++
		}
		if t.req.Owner.User == req.Owner.User {
			person++
		}
	}
	if target >= h.opts.PerTarget || person >= h.opts.PerPerson {
		return nil, ErrLimit
	}
	req.Watch, req.Record, req.Start = nil, nil, nil
	t := &terminal{req: req, opened: h.opts.Now().Round(0), over: make(chan struct{}), done: make(chan struct{})}
	t.ctx, t.end = context.WithCancelCause(h.ctx)
	h.open[t] = struct{}{}
	h.wg.Add(1)
	return t, nil
}

func (h *Hub) release(t *terminal) {
	h.mu.Lock()
	delete(h.open, t)
	h.mu.Unlock()
	t.end(nil)
	if t.unhook != nil {
		t.unhook()
	}
	close(t.done)
	h.wg.Done()
}

func (h *Hub) within(usual, stopping time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.Background(), usual)
	unhook := context.AfterFunc(h.ctx, func() {
		last := time.NewTimer(stopping)
		defer last.Stop()
		select {
		case <-ctx.Done():
		case <-last.C:
			cancel()
		}
	})
	return ctx, func() {
		unhook()
		cancel()
	}
}

func (h *Hub) recordEnd(t *terminal, reason Reason, minutes int64) {
	ctx, cancel := h.within(recordWait, lastRecordWait)
	defer cancel()
	t.req.Ended(ctx, reason, minutes)
}

func (t *terminal) cause() Reason {
	var e ending
	if errors.As(context.Cause(t.ctx), &e) {
		return e.reason
	}
	return SignedOut
}

func (t *terminal) refusal(err error) error {
	if t.ctx.Err() == nil || !errors.Is(err, ErrEnded) {
		return err
	}
	switch t.cause() {
	case SignedOut:
		return ErrLogin
	case ServerStopped:
		return ErrStop
	}
	return err
}

func (t *terminal) finished() bool {
	select {
	case <-t.over:
		return true
	default:
		return t.ctx.Err() != nil
	}
}

func (t *terminal) allowed(ctx context.Context) error {
	if t.ctx.Err() != nil {
		return ErrEnded
	}
	reason, err := t.req.Access(ctx)
	if err != nil {
		return err
	}
	if reason != "" {
		t.end(ending{reason})
		return ErrAccess
	}
	return nil
}

func (h *Hub) Open(req Request) (string, error) {
	t, err := h.reserve(req)
	if err != nil {
		return "", err
	}
	watch, stop := req.Watch(h.ctx, h.opts.Every)
	ended := context.AfterFunc(watch, func() {
		if h.ctx.Err() == nil {
			t.end(ending{SignedOut})
		}
	})
	t.unhook = func() {
		ended()
		stop()
	}
	if watch.Err() != nil {
		h.release(t)
		return "", ErrLogin
	}
	if err := t.allowed(h.ctx); err != nil {
		h.release(t)
		return "", t.refusal(err)
	}
	if err := req.Record(); err != nil {
		h.release(t)
		return "", err
	}
	if err := t.allowed(h.ctx); err != nil {
		h.recordEnd(t, NotStarted, 0)
		h.release(t)
		return "", t.refusal(err)
	}
	ctx, cancel := h.within(h.opts.StartWait, min(h.opts.StartWait, lastStartWait))
	id, shell, err := req.Start(ctx)
	cancel()
	if err == nil {
		if err = h.name(t, id, shell); err != nil {
			h.shut(shell, Failed)
		}
	}
	if err != nil {
		reason := NotStarted
		if errors.Is(err, ErrUnconfirmed) {
			reason = Unconfirmed
		}
		h.recordEnd(t, reason, 0)
		h.release(t)
		return "", err
	}
	late := t.allowed(h.ctx)
	if late != nil && t.ctx.Err() == nil {
		t.end(ending{AccessLost})
	}
	go h.run(t)
	if late != nil {
		<-t.done
		return "", t.refusal(late)
	}
	return id, nil
}

var ErrUnconfirmed = errors.New("whether the terminal started is not known")

func (h *Hub) name(t *terminal, id string, shell Shell) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	for other := range h.open {
		if other.id == id && other.req.Owner.Target == t.req.Owner.Target {
			return ErrUnconfirmed
		}
	}
	t.id, t.shell = id, shell
	return nil
}

func (h *Hub) shut(shell Shell, reason Reason) {
	ctx, cancel := context.WithTimeout(context.Background(), h.opts.CloseWait)
	defer cancel()
	_ = shell.Close(ctx, reason)
}

func (h *Hub) run(t *terminal) {
	h.wg.Add(1)
	defer h.wg.Done()
	h.serve(t)
	if t.req.After == nil {
		return
	}
	ctx, cancel := h.within(recordWait, lastRecordWait)
	defer cancel()
	t.req.After(ctx)
}

func (h *Hub) serve(t *terminal) {
	defer h.release(t)
	tick := time.NewTicker(h.opts.Every)
	defer tick.Stop()
	for running := true; running; {
		select {
		case <-t.shell.Done():
			t.reason, running = t.shell.Reason(), false
		case <-t.ctx.Done():
			t.reason, running = t.cause(), false
		case <-tick.C:
			_ = t.allowed(t.ctx)
		}
	}
	close(t.over)
	h.shut(t.shell, t.reason)
	h.recordEnd(t, t.reason, int64(max(0, h.opts.Now().Round(0).Sub(t.opened))/time.Minute))
}

func (h *Hub) matching(match func(*terminal) bool) []*terminal {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []*terminal
	for t := range h.open {
		if match(t) {
			out = append(out, t)
		}
	}
	return out
}

func (h *Hub) List(user, target int64) []Info {
	out := []Info{}
	for _, t := range h.matching(func(t *terminal) bool {
		return t.id != "" && !t.finished() && t.req.Owner.User == user && t.req.Owner.Target == target
	}) {
		out = append(out, Info{ID: t.id, Kind: t.req.Kind, Label: t.req.Label, Login: t.req.Owner.Login, Opened: t.opened})
	}
	slices.SortFunc(out, func(a, b Info) int {
		if c := a.Opened.Compare(b.Opened); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func (h *Hub) Unknown(target int64, ids []string) []string {
	known := map[string]bool{}
	opening := 0
	h.matching(func(t *terminal) bool {
		if t.req.Owner.Target != target {
			return false
		}
		if t.id == "" {
			opening++
		}
		known[t.id] = true
		return true
	})
	if opening > 1 {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return known[id] })
}

func (h *Hub) End(ctx context.Context, user, target int64, id string, reason Reason) bool {
	found := h.matching(func(t *terminal) bool {
		return id != "" && t.id == id && t.req.Owner.User == user && t.req.Owner.Target == target
	})
	endAll(ctx, found, reason)
	return len(found) > 0
}

func (h *Hub) EndTarget(ctx context.Context, user, target int64, reason Reason) {
	h.Forget(user, target)
	endAll(ctx, h.matching(func(t *terminal) bool { return t.req.Owner.User == user && t.req.Owner.Target == target }), reason)
}

func endAll(ctx context.Context, all []*terminal, reason Reason) {
	for _, t := range all {
		t.end(ending{reason})
	}
	for _, t := range all {
		select {
		case <-t.done:
		case <-ctx.Done():
			return
		}
	}
}

func (h *Hub) Close() {
	h.mu.Lock()
	h.closed = true
	h.mu.Unlock()
	h.end(ending{ServerStopped})
	h.wg.Wait()
}
