package main

import (
	"context"
	"io"
	"log"
	"time"

	"taskto.ai/taskto/internal/nodeactivity"
	"taskto.ai/taskto/internal/nodereport"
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
	resume := func() { running.order(nodeactivity.ResumeOrder) }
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

func (p *Panel) atRest() (release func(), idle bool) {
	release, idle = p.quiet()
	if !idle {
		return nil, false
	}
	if state, _ := p.client.snapshot(); state != clientRunning && !p.nothingRuns() {
		release()
		return nil, false
	}
	return release, true
}

func (p *Panel) nothingRuns() bool {
	ctx, cancel := context.WithTimeout(context.Background(), holdAnswer)
	defer cancel()
	out, err := p.client.command(ctx, "", "running", nodereport.Flag)
	var work nodereport.Work
	if err == nil {
		work, err = nodereport.Read[nodereport.Work](out)
	}
	if err != nil {
		log.Printf("update: what runs here can't be read: %v", err)
		return false
	}
	return len(work.Running) == 0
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
