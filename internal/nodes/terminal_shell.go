package nodes

import (
	"context"
	"errors"
	"sync"
	"time"

	"taskto.ai/taskto/internal/deskterm"
)

type remoteTerminal struct {
	client *terminalClient
	id     string

	life context.Context
	stop context.CancelFunc
	kept chan struct{}
	done chan struct{}
	wake chan struct{}

	typing chan struct{}
	seq    int64

	mu     sync.Mutex
	reason deskterm.Reason
	gone   bool
	size   *deskterm.Size
}

func newRemoteTerminal(client *terminalClient, id string) *remoteTerminal {
	life, stop := context.WithCancel(context.Background())
	t := &remoteTerminal{client: client, id: id, life: life, stop: stop, kept: make(chan struct{}), done: make(chan struct{}),
		wake: make(chan struct{}, 1), typing: make(chan struct{}, 1)}
	go t.keep()
	return t
}

func (t *remoteTerminal) Done() <-chan struct{} { return t.done }

func (t *remoteTerminal) Reason() deskterm.Reason {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.reason
}

func (t *remoteTerminal) finish(reason deskterm.Reason, gone bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.gone = t.gone || gone
	if t.reason != "" {
		return
	}
	t.reason = reason
	close(t.done)
}

func (t *remoteTerminal) finished() bool {
	select {
	case <-t.done:
		return true
	default:
		return false
	}
}

func (t *remoteTerminal) judge(err error) error {
	var refusal *terminalRefusal
	switch {
	case errors.Is(err, errTerminalOffline):
		return errTerminalOffline
	case !errors.As(err, &refusal):
		t.finish(deskterm.Failed, false)
	case refusal.code == "ended":
		t.finish(refusal.reason, true)
	case refusal.code == "not_found":
		t.finish(deskterm.Lost, true)
	case refusal.code == "terminals_off":
		t.finish(deskterm.Off, true)
	case refusal.code == "closed":
		t.finish(deskterm.Lost, false)
	default:
		t.finish(deskterm.Failed, false)
	}
	return deskterm.ErrEnded
}

func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (t *remoteTerminal) wanted() *deskterm.Size {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.size
}

func (t *remoteTerminal) sized(sent *deskterm.Size) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.size == sent {
		t.size = nil
	}
}

func (t *remoteTerminal) ask() error {
	size := t.wanted()
	if size == nil {
		return t.client.renew(t.life, t.id)
	}
	err := t.client.resize(t.life, t.id, *size)
	if err == nil {
		t.sized(size)
	}
	return err
}

func (t *remoteTerminal) keep() {
	defer close(t.kept)
	heard := time.Now()
	wait := t.client.waits.renew
	for {
		timer := time.NewTimer(wait)
		select {
		case <-t.life.Done():
		case <-t.done:
		case <-t.wake:
		case <-timer.C:
		}
		timer.Stop()
		if t.life.Err() != nil || t.finished() {
			return
		}
		asked := time.Now()
		err := t.ask()
		if t.life.Err() != nil {
			return
		}
		switch {
		case err == nil:
			heard, wait = asked, t.client.waits.renew
			if t.wanted() != nil {
				wait = 0
			}
		case !errors.Is(t.judge(err), errTerminalOffline):
			return
		case time.Since(heard) >= t.client.waits.lost:
			t.finish(deskterm.Lost, false)
			return
		default:
			wait = t.client.waits.retry
		}
	}
}

func (t *remoteTerminal) Resize(_ context.Context, size deskterm.Size) error {
	if !size.Valid() {
		return deskterm.ErrSize
	}
	if t.finished() {
		return deskterm.ErrEnded
	}
	t.mu.Lock()
	t.size = &size
	t.mu.Unlock()
	select {
	case t.wake <- struct{}{}:
	default:
	}
	return nil
}

func (t *remoteTerminal) Read(ctx context.Context, after int64) (int64, []byte, error) {
	for {
		over, asked := t.finished(), time.Now()
		start, data, err := t.client.output(ctx, t.id, after)
		if err == nil {
			if len(data) == 0 && time.Since(asked) < t.client.waits.retry {
				sleep(ctx, t.client.waits.retry)
			}
			return start, data, nil
		}
		if ctx.Err() != nil {
			return 0, nil, ctx.Err()
		}
		var refusal *terminalRefusal
		if errors.As(err, &refusal) && refusal.code == "cursor" {
			return 0, nil, deskterm.ErrCursor
		}
		if !errors.Is(t.judge(err), errTerminalOffline) || over {
			return 0, nil, deskterm.ErrEnded
		}
		if !sleep(ctx, t.client.waits.retry) {
			return 0, nil, ctx.Err()
		}
	}
}

func (t *remoteTerminal) Input(ctx context.Context, data []byte) error {
	select {
	case t.typing <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	case <-t.done:
		return deskterm.ErrEnded
	}
	defer func() { <-t.typing }()
	idle := t.client.waits.retry
	for len(data) > 0 {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		taken, err := t.deliver(data[:min(len(data), deskterm.Chunk)])
		if err != nil {
			return err
		}
		if taken == 0 && !sleep(ctx, idle) {
			return ctx.Err()
		}
		data = data[taken:]
	}
	return nil
}

func (t *remoteTerminal) deliver(data []byte) (int, error) {
	for {
		if t.life.Err() != nil || t.finished() {
			return 0, deskterm.ErrEnded
		}
		taken, err := t.client.input(t.life, t.id, t.seq+1, data)
		if err == nil {
			t.seq++
			return taken, nil
		}
		if t.life.Err() != nil {
			return 0, deskterm.ErrEnded
		}
		if err := t.judge(err); !errors.Is(err, errTerminalOffline) {
			return 0, err
		}
		if !sleep(t.life, t.client.waits.retry) {
			return 0, deskterm.ErrEnded
		}
	}
}

func (t *remoteTerminal) Close(ctx context.Context, _ deskterm.Reason) error {
	t.stop()
	<-t.kept
	for {
		t.mu.Lock()
		gone := t.gone
		t.mu.Unlock()
		if gone {
			return nil
		}
		err := t.client.close(ctx, t.id)
		var refusal *terminalRefusal
		switch {
		case err == nil:
			return nil
		case errors.As(err, &refusal):
			if refusal.code == "ended" || refusal.code == "not_found" || refusal.code == "terminals_off" {
				return nil
			}
			return err
		case !errors.Is(err, errTerminalOffline), t.client.to() == nil:
			return err
		}
		if !sleep(ctx, t.client.waits.retry) {
			return err
		}
	}
}
