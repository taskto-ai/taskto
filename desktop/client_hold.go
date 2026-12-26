package main

import (
	"io"
	"time"

	"taskto.ai/taskto/internal/nodeactivity"
)

const holdAnswer = 15 * time.Second

func (c *localClient) answered(reply nodeactivity.HoldReply) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.answer != nil && reply.Number == c.holds {
		c.answer <- reply
		c.answer = nil
	}
}

func (c *localClient) hold(within time.Duration) (release func(), idle bool) {
	c.mu.Lock()
	running := c.child
	if running == nil {
		c.mu.Unlock()
		return func() {}, true
	}
	if c.state != clientRunning {
		c.mu.Unlock()
		return nil, false
	}
	c.holds++
	answer := make(chan nodeactivity.HoldReply, 1)
	c.answer = answer
	order := nodeactivity.HoldOrder(c.holds)
	c.mu.Unlock()
	resume := func() { _, _ = io.WriteString(running.stdin, nodeactivity.ResumeOrder+"\n") }
	if _, err := io.WriteString(running.stdin, order+"\n"); err != nil {
		return nil, false
	}
	select {
	case reply := <-answer:
		if reply.Quiet {
			return resume, true
		}
		return nil, false
	case <-running.done:
		return nil, false
	case <-time.After(within):
		resume()
		return nil, false
	}
}

func (p *Panel) quiet() (release func(), idle bool) {
	if !p.starting.TryLock() {
		return nil, false
	}
	resume, idle := p.client.hold(holdAnswer)
	if !idle {
		p.starting.Unlock()
		return nil, false
	}
	return func() {
		resume()
		p.starting.Unlock()
	}, true
}
