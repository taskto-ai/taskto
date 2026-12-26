package main

import (
	"sync"

	"taskto.ai/taskto/internal/nodeactivity"
)

type oneQuestion struct {
	mu   sync.Mutex
	open bool
}

func (q *oneQuestion) begin() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.open {
		return false
	}
	q.open = true
	return true
}

func (q *oneQuestion) finish() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.open = false
}

type ending struct {
	question *oneQuestion
	running  func() *nodeactivity.Report
	ask      func(running *nodeactivity.Report) bool
	end      func()
}

func (q *ending) request() {
	if !q.question.begin() {
		return
	}
	running := q.running()
	agreed := atWork(running) == 0 || q.ask(running)
	q.question.finish()
	if agreed {
		q.end()
	}
}

func (q *ending) allows(personAsked bool) bool {
	if personAsked {
		go q.request()
	}
	return !personAsked
}

func (p *Panel) Quit() { go p.quit() }

func (p *Panel) HasTray() bool { return p.hasTray() }
