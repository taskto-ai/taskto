package agentbrowser

import (
	"context"
	"sync"

	"taskto.ai/taskto/internal/browser"
)

type turnKey struct {
	user int64
	kind browser.Kind
}

type turn struct {
	busy  chan struct{}
	users int
}

type turns struct {
	mu   sync.Mutex
	open map[turnKey]*turn
}

func (t *turns) take(ctx context.Context, user int64, kind browser.Kind) (release func(), err error) {
	key := turnKey{user, kind}
	t.mu.Lock()
	if t.open == nil {
		t.open = map[turnKey]*turn{}
	}
	mine := t.open[key]
	if mine == nil {
		mine = &turn{busy: make(chan struct{}, 1)}
		t.open[key] = mine
	}
	mine.users++
	t.mu.Unlock()
	leave := func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if mine.users--; mine.users == 0 {
			delete(t.open, key)
		}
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
