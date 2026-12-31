package cliaccounts

import (
	"context"
	"sync"
)

type turnLocks struct {
	mu   sync.Mutex
	held map[string]chan struct{}
}

func (l *turnLocks) lock(ctx context.Context, turn string) (func(), error) {
	for {
		unlock, busy := l.try(turn)
		if busy == nil {
			return unlock, nil
		}
		select {
		case <-busy:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (l *turnLocks) try(turn string) (unlock func(), busy <-chan struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if ch := l.held[turn]; ch != nil {
		return nil, ch
	}
	if l.held == nil {
		l.held = map[string]chan struct{}{}
	}
	ch := make(chan struct{})
	l.held[turn] = ch
	return sync.OnceFunc(func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		delete(l.held, turn)
		close(ch)
	}), nil
}

func (l *turnLocks) has(turn string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.held[turn] != nil
}
