package winpipe

import (
	"context"
	"net"
	"sync"

	"golang.org/x/sys/windows"
)

func (l *Listener) Serve(parent context.Context) error {
	if !l.control {
		return ErrPeer
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	l.mu.Lock()
	pipes := l.pipes
	l.pipes = nil
	if len(pipes) != 0 {
		l.cancel = cancel
	}
	l.mu.Unlock()
	if len(pipes) == 0 {
		return net.ErrClosed
	}
	var workers sync.WaitGroup
	for _, h := range pipes {
		workers.Go(func() {
			defer func() { _ = windows.CloseHandle(h) }()
			l.answer(ctx, h)
		})
	}
	workers.Wait()
	return ctx.Err()
}

func (l *Listener) answer(ctx context.Context, h windows.Handle) {
	for ctx.Err() == nil {
		_, err := overlapped(ctx, h, func(ov *windows.Overlapped) error { return windows.ConnectNamedPipe(h, ov) })
		if err == nil && l.verify(ctx, h, Identity{}) {
			acknowledge(ctx, h)
		}
		if ctx.Err() != nil || windows.DisconnectNamedPipe(h) != nil {
			return
		}
	}
}

func acknowledge(parent context.Context, h windows.Handle) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	if _, err := overlapped(ctx, h, func(ov *windows.Overlapped) error { return windows.WriteFile(h, []byte{1}, nil, ov) }); err != nil {
		return
	}
	var end [1]byte
	_, _ = overlapped(ctx, h, func(ov *windows.Overlapped) error { return windows.ReadFile(h, end[:], nil, ov) })
}
