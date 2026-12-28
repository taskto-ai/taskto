package ownport

import (
	"context"
	"net"
	"sync"
)

var (
	mu   sync.Mutex
	held = map[int]bool{}
)

type listener struct {
	net.Listener
	forget func()
}

func (l *listener) Close() error {
	err := l.Listener.Close()
	l.forget()
	return err
}

func Listen(ctx context.Context) (net.Listener, error) {
	mu.Lock()
	defer mu.Unlock()
	open, err := new(net.ListenConfig).Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := open.Addr().(*net.TCPAddr).Port
	held[port] = true
	return &listener{Listener: open, forget: sync.OnceFunc(func() {
		mu.Lock()
		defer mu.Unlock()
		delete(held, port)
	})}, nil
}

func Held(port uint16) bool {
	mu.Lock()
	defer mu.Unlock()
	return held[int(port)]
}
