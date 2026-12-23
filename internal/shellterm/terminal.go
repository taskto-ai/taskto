package shellterm

import (
	"context"
	"io"
	"sync"
	"time"

	"taskto.ai/taskto/internal/ptyio"
)

type Reason string

const (
	Exited  Reason = "exited"
	Closed  Reason = "closed"
	Idle    Reason = "idle"
	Expired Reason = "expired"
	Lost    Reason = "lost"

	inputWait = 5 * time.Second
	drainWait = time.Second
)

type screen interface {
	io.ReadWriteCloser
	SetReadDeadline(at time.Time) error
	SetWriteDeadline(at time.Time) error
	resize(size ptyio.Size) error
	settle(want ptyio.Size, until, now time.Time)
}

type process struct {
	screen screen
	exited <-chan struct{}
	end    func() (natural bool)
}

type Terminal struct {
	id      string
	engine  *Engine
	process *process
	opened  moment
	stop    chan struct{}
	done    chan struct{}

	input sync.Mutex

	mu        sync.Mutex
	history   ptyio.History
	end       int64
	changed   chan struct{}
	lastInput moment
	reason    Reason
	cut       bool
	finished  bool

	sizes     sync.Mutex
	resized   ptyio.Size
	holdUntil time.Time
}

func (t *Terminal) ID() string { return t.id }

func (t *Terminal) Opened() time.Time { return t.opened.wall }

func (t *Terminal) Done() <-chan struct{} { return t.done }

func (t *Terminal) Reason() Reason {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.reason
}

func (t *Terminal) End(reason Reason) {
	t.cutOff(reason)
	<-t.done
}

func (t *Terminal) cutOff(reason Reason) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.reason == "" {
		t.reason = reason
	}
	if t.cut {
		return
	}
	t.cut = true
	clear(t.history)
	close(t.stop)
	t.wake()
}

func (t *Terminal) wake() {
	if t.changed != nil {
		close(t.changed)
		t.changed = nil
	}
}

func (t *Terminal) run() {
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		t.copyOutput()
	}()
	tick := time.NewTicker(t.engine.cfg.Check)
	defer tick.Stop()
	for running := true; running; {
		select {
		case <-tick.C:
			if reason := t.overdue(at(t.engine.cfg.Now())); reason != "" {
				t.cutOff(reason)
			}
		case <-t.stop:
			running = false
		case <-drained:
			running = false
		case <-t.process.exited:
			running = false
		}
	}
	_ = t.process.screen.SetWriteDeadline(time.Now())
	natural := t.process.end()
	_ = t.process.screen.SetReadDeadline(time.Now().Add(drainWait))
	<-drained
	_ = t.process.screen.Close()
	t.finish(natural)
}

func (t *Terminal) finish(natural bool) {
	t.mu.Lock()
	switch {
	case t.reason != "":
	case natural:
		t.reason = Exited
	default:
		t.reason = Lost
	}
	t.finished = true
	t.wake()
	t.mu.Unlock()
	t.engine.retire(t)
	close(t.done)
}

func (t *Terminal) overdue(now moment) Reason {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case now.since(t.opened) >= TotalLimit:
		return Expired
	case now.since(t.lastInput) >= IdleLimit:
		return Idle
	}
	return ""
}

type moment struct {
	awake, wall time.Time
}

func at(now time.Time) moment { return moment{awake: now, wall: now.Round(0)} }

func (m moment) since(from moment) time.Duration {
	return max(m.awake.Sub(from.awake), m.wall.Sub(from.wall))
}

func (t *Terminal) copyOutput() {
	buf := make([]byte, ptyio.Chunk)
	for {
		n, err := t.process.screen.Read(buf)
		if n > 0 {
			t.holdSize()
			t.appendOutput(buf[:n])
		}
		if err != nil {
			return
		}
	}
}

func (t *Terminal) appendOutput(data []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cut {
		return
	}
	t.end = t.history.Append(t.end, data)
	t.wake()
}

func (t *Terminal) Input(data []byte) (taken int, err error) {
	if len(data) == 0 || len(data) > ptyio.Chunk {
		return 0, ErrInput
	}
	t.input.Lock()
	defer t.input.Unlock()
	if t.over() {
		return 0, ErrEnded
	}
	if err := t.process.screen.SetWriteDeadline(time.Now().Add(inputWait)); err != nil {
		return 0, err
	}
	if taken, err = t.process.screen.Write(data); err != nil {
		if t.over() {
			err = ErrEnded
		}
		return taken, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lastInput = at(t.engine.cfg.Now())
	return taken, nil
}

func (t *Terminal) over() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cut || t.finished
}

func (t *Terminal) Resize(size ptyio.Size) error {
	if !size.Valid() {
		return ptyio.ErrSize
	}
	if t.over() {
		return ErrEnded
	}
	t.sizes.Lock()
	defer t.sizes.Unlock()
	if err := t.process.screen.resize(size); err != nil {
		return err
	}
	t.resized, t.holdUntil = size, time.Now().Add(ptyio.ResizeHold)
	return nil
}

func (t *Terminal) holdSize() {
	t.sizes.Lock()
	defer t.sizes.Unlock()
	t.process.screen.settle(t.resized, t.holdUntil, time.Now())
}

func (t *Terminal) Read(ctx context.Context, after int64) (start int64, data []byte, err error) {
	for {
		if err := ctx.Err(); err != nil {
			return 0, nil, err
		}
		t.mu.Lock()
		switch {
		case t.cut:
			t.mu.Unlock()
			return 0, nil, ErrEnded
		case after < 0 || after > t.end:
			t.mu.Unlock()
			return 0, nil, ErrCursor
		case after < t.end:
			start, data = t.history.Read(after, 0, t.end)
			t.mu.Unlock()
			return start, data, nil
		case t.finished:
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
		}
	}
}
