//go:build linux || darwin || windows

package nodes

import (
	"bytes"
	"context"
	"io"
	"sync"
	"time"

	"taskto.ai/taskto/internal/nodeactivity"
)

const holdSettle = time.Second

type sharedWriter struct {
	mu  sync.Mutex
	out io.Writer
}

func (w *sharedWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.out.Write(data)
}

type orderLines struct {
	partial []byte
	skip    bool
	orders  chan<- string
	ended   bool
}

func (l *orderLines) Write(data []byte) (int, error) {
	for _, b := range data {
		switch {
		case b == '\n':
			if !l.skip {
				l.order(string(bytes.TrimRight(l.partial, "\r")))
			}
			l.partial, l.skip = nil, false
		case len(l.partial) >= nodeactivity.MaxOrder:
			l.skip = true
		default:
			l.partial = append(l.partial, b)
		}
	}
	return len(data), nil
}

func (l *orderLines) order(line string) {
	if line == nodeactivity.EndOrder {
		l.ended = true
		return
	}
	select {
	case l.orders <- line:
	default:
	}
}

type appHold struct {
	probe   *IdleProbe
	busy    func() bool
	held    func(bool)
	settle  time.Duration
	release func()
}

func (h *appHold) follow(ctx context.Context, orders <-chan string, out io.Writer) {
	defer h.resume()
	for {
		select {
		case <-ctx.Done():
			return
		case line := <-orders:
			if number, found := nodeactivity.ParseHoldOrder(line); found {
				reply := nodeactivity.HoldReply{Number: number, Quiet: h.hold(ctx)}
				_, _ = out.Write(reply.Line())
			} else if line == nodeactivity.ResumeOrder {
				h.resume()
			}
		}
	}
}

func (h *appHold) hold(ctx context.Context) bool {
	if h.busy() {
		h.resume()
		return false
	}
	if h.release == nil {
		release, ok := h.probe.Quiesce()
		if !ok {
			return false
		}
		h.held(true)
		h.release = func() {
			h.held(false)
			release()
		}
	}
	select {
	case <-ctx.Done():
	case <-time.After(h.settle):
	}
	if ctx.Err() != nil || h.busy() {
		h.resume()
		return false
	}
	return true
}

func (h *appHold) resume() {
	if h.release != nil {
		h.release()
		h.release = nil
	}
}
