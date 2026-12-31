package agentbrowser

import (
	"context"
	"net/http"
	"sync"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/browser"
)

var errUserInControl = apierr.New(http.StatusConflict, apierr.CodeBrowserUserInControl,
	"The user has taken over the browser and is using it now, so nothing was done. Don't retry in a loop: go on with "+
		"work that doesn't need the browser, or end your turn and say in one short sentence that you wait for them to "+
		"give the browser back.")

type turnKey struct {
	user int64
	kind browser.Kind
}

type turn struct {
	busy   chan struct{}
	users  int
	acting int
	still  chan struct{}
	holds  int
	freed  chan struct{}
}

type turns struct {
	mu   sync.Mutex
	open map[turnKey]*turn
}

func (t *turns) join(key turnKey) *turn {
	if t.open == nil {
		t.open = map[turnKey]*turn{}
	}
	mine := t.open[key]
	if mine == nil {
		mine = &turn{busy: make(chan struct{}, 1)}
		t.open[key] = mine
	}
	mine.users++
	return mine
}

func (t *turns) leave(key turnKey, mine *turn) {
	if mine.users--; mine.users == 0 {
		delete(t.open, key)
	}
}

func (t *turns) take(ctx context.Context, user int64, kind browser.Kind) (release func(), err error) {
	key := turnKey{user, kind}
	t.mu.Lock()
	mine := t.join(key)
	t.mu.Unlock()
	leave := func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.leave(key, mine)
	}
	select {
	case mine.busy <- struct{}{}:
		return func() {
			<-mine.busy
			leave()
		}, nil
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	}
}

func (t *turns) takeToAct(ctx context.Context, user int64, kind browser.Kind, times controlTimes, linger time.Duration) (release func(), err error) {
	patience := time.NewTimer(times.wait)
	defer patience.Stop()
	for {
		done, err := t.take(ctx, user, kind)
		if err != nil {
			return nil, err
		}
		stop, freed := t.act(turnKey{user, kind})
		if freed == nil {
			return func() {
				after := linger
				if ctx.Err() != nil {
					after += times.cut
				}
				if after > 0 {
					time.AfterFunc(after, stop)
				} else {
					stop()
				}
				done()
			}, nil
		}
		done()
		select {
		case <-freed:
		case <-patience.C:
			return nil, errUserInControl
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (t *turns) act(key turnKey) (stop func(), held <-chan struct{}) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if mine := t.open[key]; mine.holds > 0 {
		return nil, mine.freed
	}
	mine := t.join(key)
	if mine.acting++; mine.acting == 1 {
		mine.still = make(chan struct{})
	}
	return func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if mine.acting--; mine.acting == 0 {
			close(mine.still)
		}
		t.leave(key, mine)
	}, nil
}

func (t *turns) hold(ctx context.Context, user int64, kind browser.Kind, settle time.Duration) (release func(), err error) {
	key := turnKey{user, kind}
	t.mu.Lock()
	mine := t.join(key)
	if mine.holds++; mine.holds == 1 {
		mine.freed = make(chan struct{})
	}
	var still <-chan struct{}
	if mine.acting > 0 {
		still = mine.still
	}
	t.mu.Unlock()
	drop := func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if mine.holds--; mine.holds == 0 {
			close(mine.freed)
		}
		t.leave(key, mine)
	}
	if still != nil {
		select {
		case <-still:
		case <-ctx.Done():
			drop()
			return nil, ctx.Err()
		}
	}
	return func() { time.AfterFunc(settle, drop) }, nil
}
