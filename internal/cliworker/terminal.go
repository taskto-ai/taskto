package cliworker

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

const (
	terminalPrefix       = ".terminal-"
	terminalLimit        = 8
	terminalHistory      = 256 << 10
	terminalProcessLimit = 128
	terminalChunk        = 32 << 10
)

var (
	ErrTerminalDisabled = errors.New("worker terminals are disabled")
	ErrTerminalLimit    = errors.New("too many terminals for this account")
	ErrTerminalSize     = errors.New("invalid terminal size")
	ErrTerminalCursor   = errors.New("invalid terminal output position")
	ErrTerminalEnded    = errors.New("terminal ended before it finished")
)

type TerminalOwner struct {
	Account cliowner.Account
	Login   string
}

type TerminalSize struct {
	Cols, Rows uint16
}

func (s TerminalSize) valid() bool {
	return s.Cols > 0 && s.Rows > 0 && s.Cols <= 1000 && s.Rows <= 1000
}

type Terminal struct {
	id       string
	owner    TerminalOwner
	worker   *Worker
	lifetime context.Context
	ctx      context.Context
	cancel   context.CancelFunc
	done     chan struct{}
	master   *os.File

	input     sync.Mutex
	mu        sync.Mutex
	finished  bool
	history   []byte
	floor     int64
	end       int64
	changed   chan struct{}
	idle      time.Duration
	lastInput time.Time
}

func (t *Terminal) ID() string { return t.id }

func (t *Terminal) Close() {
	t.cancel()
	<-t.done
}

func (t *Terminal) Done() <-chan struct{} { return t.done }

func (w *Worker) TerminalOf(owner TerminalOwner, id string) (*Terminal, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	t := w.terminals[id]
	if t == nil || t.master == nil || t.owner != owner || t.ctx.Err() != nil || !w.admitted(owner) {
		return nil, false
	}
	return t, true
}

func (w *Worker) admitted(owner TerminalOwner) bool {
	return !w.closed && owner.Account.Boot == w.latestBoot() && w.admissible(account{id: owner.Account.Identity}, "", "") == nil
}

func (t *Terminal) revoked() bool {
	if t.worker == nil {
		return false
	}
	if t.lifetime.Err() != nil {
		return true
	}
	t.worker.mu.Lock()
	defer t.worker.mu.Unlock()
	return !t.worker.admitted(t.owner)
}

func (w *Worker) OpenTerminal(lifetime context.Context, owner TerminalOwner, size TerminalSize) (*Terminal, error) {
	cfg := w.cfg
	if cfg.terminalIdle <= 0 || cfg.Isolation == nil || cfg.UnsafePrivileged || cfg.Node != nil || !isolationSupported {
		return nil, ErrTerminalDisabled
	}
	if !size.valid() {
		return nil, ErrTerminalSize
	}
	a := owner.Account
	if !a.Valid() || !cliowner.IsIdentity(owner.Login) || !cliowner.IsIdentity(a.Installation) || !cliowner.IsIdentity(a.Boot) {
		return nil, badRequest{errors.New("invalid terminal owner")}
	}
	if err := lifetime.Err(); err != nil {
		return nil, err
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil, ErrClosed
	}
	w.wg.Add(1)
	w.mu.Unlock()
	defer w.wg.Done()
	if err := w.deletionFence(a); err != nil {
		return nil, err
	}
	acct, err := w.resolve(a, true)
	if err != nil {
		return nil, err
	}
	w.accountsMu.Lock()
	record, exists, err := w.record(a.Identity)
	w.accountsMu.Unlock()
	if err != nil {
		return nil, err
	}
	if !exists || record.User != a.User || record.Installation != a.Installation {
		return nil, ErrTerminalDisabled
	}
	ctx, release, err := w.admit(lifetime, acct, "", "")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	t := &Terminal{id: newUUID(), owner: owner, worker: w, lifetime: lifetime, ctx: ctx, cancel: cancel, done: make(chan struct{}), idle: cfg.terminalIdle}
	if err := w.reserveTerminal(t); err != nil {
		cancel()
		release()
		return nil, err
	}
	finish := func() {
		cancel()
		w.mu.Lock()
		delete(w.terminals, t.id)
		w.mu.Unlock()
		close(t.done)
		release()
	}
	process, err := w.startTerminal(ctx, acct, size)
	if err != nil {
		finish()
		return nil, err
	}
	t.history = make([]byte, terminalHistory)
	w.mu.Lock()
	t.master = process.master
	t.lastInput = time.Now()
	w.mu.Unlock()
	w.wg.Go(func() {
		defer finish()
		t.run(process)
	})
	if err := ctx.Err(); err != nil {
		t.Close()
		return nil, err
	}
	return t, nil
}

func (w *Worker) reserveTerminal(t *Terminal) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return ErrClosed
	}
	if w.paused {
		return ErrPaused
	}
	if t.owner.Account.Boot != w.latestBoot() {
		return ErrStaleBoot
	}
	n := 0
	for _, other := range w.terminals {
		if other.owner.Account.Identity == t.owner.Account.Identity {
			n++
		}
	}
	if n >= terminalLimit {
		return ErrTerminalLimit
	}
	if w.terminals == nil {
		w.terminals = make(map[string]*Terminal)
	}
	w.terminals[t.id] = t
	return nil
}

func (w *Worker) endEarlierTerminals(boot string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, t := range w.terminals {
		if t.owner.Account.Boot != boot {
			t.cancel()
		}
	}
}

type terminalProcess struct {
	master *os.File
	stop   func()
	exited <-chan struct{}
}

func (t *Terminal) run(p terminalProcess) {
	defer t.master.Close()
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		buf := make([]byte, terminalChunk)
		for {
			n, err := t.master.Read(buf)
			if n > 0 {
				t.appendOutput(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	natural := false
	timer := time.NewTimer(t.idle)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			t.mu.Lock()
			left := t.idle - time.Since(t.lastInput)
			t.mu.Unlock()
			if left > 0 {
				timer.Reset(left)
				continue
			}
		case <-t.ctx.Done():
		case <-drained:
			natural = true
		case <-p.exited:
			natural = true
		}
		break
	}
	_ = t.master.SetWriteDeadline(time.Now())
	p.stop()
	_ = t.master.SetReadDeadline(time.Now().Add(time.Second))
	<-drained
	t.mu.Lock()
	t.finished = natural && t.ctx.Err() == nil
	t.mu.Unlock()
}

func (t *Terminal) Input(data []byte) error {
	if len(data) == 0 || len(data) > terminalChunk {
		return badRequest{errors.New("invalid terminal input length")}
	}
	t.input.Lock()
	defer t.input.Unlock()
	if t.ctx.Err() != nil {
		return io.ErrClosedPipe
	}
	if err := t.master.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	if _, err := t.master.Write(data); err != nil {
		return err
	}
	t.mu.Lock()
	t.lastInput = time.Now()
	t.mu.Unlock()
	return nil
}

func (t *Terminal) Resize(size TerminalSize) error {
	if !size.valid() {
		return ErrTerminalSize
	}
	if t.ctx.Err() != nil {
		return io.ErrClosedPipe
	}
	return resizeTerminal(t.master, size)
}

func (t *Terminal) appendOutput(data []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	i := t.end % terminalHistory
	n := copy(t.history[i:], data)
	copy(t.history[:], data[n:])
	t.end += int64(len(data))
	if t.changed != nil {
		close(t.changed)
		t.changed = nil
	}
}

func (t *Terminal) Read(ctx context.Context, after int64) (start int64, data []byte, err error) {
	for {
		if err := ctx.Err(); err != nil {
			return 0, nil, err
		}
		if t.revoked() {
			return 0, nil, ErrTerminalEnded
		}
		t.mu.Lock()
		if t.ctx.Err() != nil && !t.finished {
			t.mu.Unlock()
			return 0, nil, ErrTerminalEnded
		}
		if after < 0 || after > t.end {
			t.mu.Unlock()
			return 0, nil, ErrTerminalCursor
		}
		if after < t.end {
			start = max(after, t.floor, t.end-terminalHistory)
			data = make([]byte, min(t.end-start, terminalChunk))
			n := copy(data, t.history[start%terminalHistory:])
			copy(data[n:], t.history[:])
			t.mu.Unlock()
			return start, data, nil
		}
		if t.finished {
			t.mu.Unlock()
			return 0, nil, io.EOF
		}
		if t.changed == nil {
			t.changed = make(chan struct{})
		}
		changed := t.changed
		t.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return 0, nil, ctx.Err()
		case <-t.ctx.Done():
		}
	}
}

func (w *Worker) reserveTerminalUID() (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	uid := w.cfg.Isolation.UIDBase + maxHome + w.terminalSerial
	if uid > maxUID {
		return 0, ErrTerminalDisabled
	}
	w.terminalSerial++
	return uid, nil
}

func (w *Worker) cleanTerminal(uid int, home string) {
	if err := killUID(uid, uidWait, w.killAllAs); err != nil {
		slog.Error("cliworker: terminal jobs could not be stopped")
		if w.cfg.terminalFailure != nil {
			w.cfg.terminalFailure()
		}
		return
	}
	if err := removeTree(home, true); err != nil {
		slog.Warn("cliworker: could not clean up a terminal directory")
	}
}
