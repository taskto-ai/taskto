package winpipe

import (
	"context"
	"net"
	"sync"

	"golang.org/x/sys/windows"
)

func (l *Listener) Serve(parent context.Context, handle func(context.Context, []byte) []byte) error {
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
			l.answer(ctx, h, handle)
		})
	}
	workers.Wait()
	return ctx.Err()
}

func (l *Listener) answer(ctx context.Context, h windows.Handle, handle func(context.Context, []byte) []byte) {
	for ctx.Err() == nil {
		_, err := overlapped(ctx, h, func(ov *windows.Overlapped) error { return windows.ConnectNamedPipe(h, ov) })
		if err == nil && l.verify(ctx, h, Identity{}) {
			acknowledge(ctx, h, handle)
		}
		if ctx.Err() != nil || windows.DisconnectNamedPipe(h) != nil {
			return
		}
	}
}

const requestLimit = 4096

func acknowledge(parent context.Context, h windows.Handle, handle func(context.Context, []byte) []byte) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	if _, err := overlapped(ctx, h, func(ov *windows.Overlapped) error { return windows.WriteFile(h, []byte{1}, nil, ov) }); err != nil {
		return
	}
	request := make([]byte, requestLimit)
	n, err := overlapped(ctx, h, func(ov *windows.Overlapped) error { return windows.ReadFile(h, request, nil, ov) })
	if err != nil || n == 0 || n > requestLimit || handle == nil {
		return
	}
	reply := handle(parent, request[:n])
	if len(reply) == 0 || len(reply) > requestLimit {
		return
	}
	ctx, cancel = context.WithTimeout(parent, timeout)
	defer cancel()
	if _, err := overlapped(ctx, h, func(ov *windows.Overlapped) error { return windows.WriteFile(h, reply, nil, ov) }); err != nil {
		return
	}
	var end [1]byte
	_, _ = overlapped(ctx, h, func(ov *windows.Overlapped) error { return windows.ReadFile(h, end[:], nil, ov) })
}
