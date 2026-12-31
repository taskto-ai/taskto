package agentbrowser

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/websocket"

	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliowner"
)

type controlTimes struct {
	wait   time.Duration
	cut    time.Duration
	popup  time.Duration
	settle time.Duration
	idle   time.Duration
	tick   time.Duration
	silent time.Duration
	answer time.Duration
}

var defaultControlTimes = controlTimes{
	wait:   10 * time.Second,
	cut:    3 * time.Second,
	popup:  browser.WindowWait,
	settle: 500 * time.Millisecond,
	idle:   5 * time.Minute,
	tick:   5 * time.Second,
	silent: 30 * time.Second,
	answer: 5 * time.Second,
}

const (
	controlTake    = "take"
	controlRelease = "release"
	controlInput   = "input"
	controlTaken   = "taken"
	controlIdle    = "idle"
	controlPing    = "ping"
)

type controlMessage struct {
	Type string `json:"type"`
	ID   int64  `json:"id,omitempty"`
}

type liveFrame struct {
	text bool
	data []byte
}

var liveFrames = websocket.Codec{Unmarshal: func(data []byte, kind byte, v any) error {
	*v.(*liveFrame) = liveFrame{text: kind == websocket.TextFrame, data: data}
	return nil
}}

type liveControl struct {
	s    *Service
	ctx  context.Context
	user int64
	acct cliowner.Account
	ws   *websocket.Conn
	live io.Closer

	rest  []byte
	heard atomic.Int64
	input atomic.Int64
	start time.Time

	say chan controlMessage

	mu      sync.Mutex
	ended   bool
	cancel  context.CancelFunc
	running sync.WaitGroup
}

func (s *Service) newLiveControl(ctx context.Context, acct cliowner.Account, ws *websocket.Conn, live io.Closer) *liveControl {
	c := &liveControl{s: s, ctx: ctx, user: acct.User, acct: acct, ws: ws, live: live, start: time.Now(), say: make(chan controlMessage, 16), cancel: func() {}}
	go c.speak()
	return c
}

func (c *liveControl) speak() {
	for {
		select {
		case m := <-c.say:
			if websocket.JSON.Send(c.ws, m) != nil {
				return
			}
		case <-c.ctx.Done():
			return
		}
	}
}

func (c *liveControl) tell(m controlMessage) {
	select {
	case c.say <- m:
	default:
	}
}

func (c *liveControl) mark(at *atomic.Int64) { at.Store(int64(time.Since(c.start))) }

func (c *liveControl) since(at *atomic.Int64) time.Duration {
	return time.Since(c.start) - time.Duration(at.Load())
}

func (c *liveControl) Read(p []byte) (int, error) {
	for len(c.rest) == 0 {
		var f liveFrame
		if err := liveFrames.Receive(c.ws, &f); err != nil {
			return 0, err
		}
		c.mark(&c.heard)
		if !f.text {
			c.rest = f.data
			continue
		}
		var m controlMessage
		if json.Unmarshal(f.data, &m) == nil {
			c.handle(m)
		}
	}
	n := copy(p, c.rest)
	c.rest = c.rest[n:]
	return n, nil
}

func (c *liveControl) Write(p []byte) (int, error) { return c.ws.Write(p) }

func (c *liveControl) handle(m controlMessage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch m.Type {
	case controlTake:
		c.cancel()
		if c.ended {
			return
		}
		ctx, cancel := context.WithCancel(context.WithoutCancel(c.ctx))
		c.cancel = cancel
		c.mark(&c.input)
		c.running.Go(func() { c.hold(ctx, m.ID) })
	case controlRelease:
		c.cancel()
	case controlInput:
		c.mark(&c.input)
	}
}

func (c *liveControl) hold(ctx context.Context, id int64) {
	times := c.s.times
	release, err := c.s.turns.hold(ctx, c.user, browser.Personal, times.settle)
	if err != nil {
		return
	}
	defer release()
	if err := c.calm(ctx); err != nil {
		if ctx.Err() == nil {
			slog.WarnContext(ctx, "browser control refused: a page may still act", "user", c.user, "err", err)
			c.shut(ctx)
		}
		return
	}
	c.mark(&c.input)
	c.mark(&c.heard)
	c.tell(controlMessage{Type: controlTaken, ID: id})
	slog.InfoContext(ctx, "browser control taken", "user", c.user)
	defer slog.InfoContext(ctx, "browser control ended", "user", c.user)
	tick := time.NewTicker(times.tick)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		switch {
		case c.since(&c.heard) >= times.silent:
			c.shut(ctx)
			return
		case c.since(&c.input) >= times.idle:
			c.tell(controlMessage{Type: controlIdle, ID: id})
			select {
			case <-ctx.Done():
			case <-time.After(times.answer):
				c.shut(ctx)
			}
			return
		}
		c.tell(controlMessage{Type: controlPing})
	}
}

func (c *liveControl) calm(ctx context.Context) error {
	_, err := c.s.b.Do(ctx, c.acct, browser.Action{Op: browser.OpCalm, Browser: browser.Personal, Running: true})
	if errors.Is(err, browser.ErrNotRunning) {
		return nil
	}
	return err
}

func (c *liveControl) shut(ctx context.Context) {
	_ = c.live.Close()
	closeWS(c.ws)
	<-ctx.Done()
}

func (c *liveControl) finish() {
	c.mu.Lock()
	c.ended = true
	c.cancel()
	c.mu.Unlock()
	c.running.Wait()
}
