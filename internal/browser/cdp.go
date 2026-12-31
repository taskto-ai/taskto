package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

type cdp struct {
	w io.WriteCloser

	wmu sync.Mutex

	mu      sync.Mutex
	next    int64
	pending map[int64]chan cdpReply
	err     error
	cause   error
	done    chan struct{}
	events  chan cdpEvent
	watch   func(session, method string, params json.RawMessage)
}

type cdpEvent struct {
	Session string
	Method  string
	Params  json.RawMessage
}

const (
	eventQueue   = 1024
	eventWorkers = 8
)

var errEventBacklog = errors.New("devtools: the events piled up faster than they were handled")

type cdpReply struct {
	Result json.RawMessage `json:"result"`
	Error  *cdpError       `json:"error"`
}

type cdpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *cdpError) Error() string { return fmt.Sprintf("devtools: %s (%d)", e.Message, e.Code) }

const maxMessage = 32 << 20

var errPipeClosed = errors.New("the browser closed its DevTools pipe")

func newCDP(w io.WriteCloser, r io.Reader) *cdp { return newCDPEvents(w, r, nil) }

func newCDPEvents(w io.WriteCloser, r io.Reader, handle func(cdpEvent)) *cdp {
	c := &cdp{w: w, pending: map[int64]chan cdpReply{}, done: make(chan struct{})}
	if handle != nil {
		c.events = make(chan cdpEvent, eventQueue)
		for range eventWorkers {
			go c.handleEvents(handle)
		}
	}
	go c.read(r)
	return c
}

func (c *cdp) onEvent(watch func(session, method string, params json.RawMessage)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.watch = watch
}

func (c *cdp) handleEvents(handle func(cdpEvent)) {
	for {
		select {
		case ev := <-c.events:
			handle(ev)
		case <-c.done:
			return
		}
	}
}

func (c *cdp) dispatch(ev cdpEvent) {
	if c.events == nil {
		return
	}
	select {
	case c.events <- ev:
	default:
		c.mu.Lock()
		c.cause = errEventBacklog
		c.mu.Unlock()
		_ = c.w.Close()
	}
}

func (c *cdp) read(r io.Reader) {
	br := bufio.NewReaderSize(r, 64<<10)
	var err error
	for {
		var msg []byte
		msg, err = readMessage(br)
		if err != nil {
			break
		}
		var m struct {
			ID        *int64          `json:"id"`
			Method    string          `json:"method"`
			Params    json.RawMessage `json:"params"`
			SessionID string          `json:"sessionId"`
			cdpReply
		}
		if json.Unmarshal(msg, &m) != nil {
			continue
		}
		if m.ID == nil {
			if m.Method != "" {
				c.mu.Lock()
				watch := c.watch
				c.mu.Unlock()
				if watch != nil {
					watch(m.SessionID, m.Method, m.Params)
				}
				c.dispatch(cdpEvent{Session: m.SessionID, Method: m.Method, Params: m.Params})
			}
			continue
		}
		c.mu.Lock()
		ch := c.pending[*m.ID]
		delete(c.pending, *m.ID)
		c.mu.Unlock()
		if ch != nil {
			ch <- m.cdpReply
		}
	}
	if errors.Is(err, io.EOF) {
		err = errPipeClosed
	}
	c.mu.Lock()
	if c.cause != nil {
		err = c.cause
	}
	c.err = err
	for id, ch := range c.pending {
		close(ch)
		delete(c.pending, id)
	}
	c.mu.Unlock()
	close(c.done)
}

func readMessage(br *bufio.Reader) ([]byte, error) {
	var msg []byte
	for {
		chunk, err := br.ReadSlice(0)
		msg = append(msg, chunk...)
		if len(msg) > maxMessage {
			return nil, errors.New("devtools: a message over 32 MiB")
		}
		switch {
		case err == nil:
			return msg[:len(msg)-1], nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		default:
			return nil, err
		}
	}
}

func (c *cdp) Call(ctx context.Context, session, method string, params, out any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		return err
	}
	c.next++
	id := c.next
	ch := make(chan cdpReply, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	msg := map[string]any{"id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	if session != "" {
		msg["sessionId"] = session
	}
	b, err := json.Marshal(msg)
	if err != nil {
		c.forget(id)
		return err
	}
	c.wmu.Lock()
	err = ctx.Err()
	if err == nil {
		if _, werr := c.w.Write(append(b, 0)); werr != nil {
			err = fmt.Errorf("devtools: writing to the browser: %w", werr)
		}
	}
	c.wmu.Unlock()
	if err != nil {
		c.forget(id)
		return err
	}
	select {
	case rep, ok := <-ch:
		if !ok {
			return c.closedErr()
		}
		if rep.Error != nil {
			return rep.Error
		}
		if out != nil && len(rep.Result) > 0 {
			return json.Unmarshal(rep.Result, out)
		}
		return nil
	case <-ctx.Done():
		c.forget(id)
		return &unansweredError{ctx.Err()}
	}
}

type unansweredError struct{ err error }

func (e *unansweredError) Error() string { return e.err.Error() }

func (e *unansweredError) Unwrap() error { return e.err }

func (c *cdp) forget(id int64) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

func (c *cdp) closedErr() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return c.err
	}
	return errPipeClosed
}

func (c *cdp) Done() <-chan struct{} { return c.done }

func (c *cdp) overflow() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cause
}

func (c *cdp) Close() error { return c.w.Close() }
