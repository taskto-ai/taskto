package main

import (
	"sync"

	"taskto.ai/taskto/internal/nodeactivity"
)

type quitting struct {
	running func() *nodeactivity.Report
	ask     func(running *nodeactivity.Report) bool
	quit    func()

	mu     sync.Mutex
	asking bool
}

func (q *quitting) begin() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.asking {
		return false
	}
	q.asking = true
	return true
}

func (q *quitting) finish() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.asking = false
}

func (q *quitting) agreed() bool {
	if !q.begin() {
		return false
	}
	defer q.finish()
	running := q.running()
	return atWork(running) == 0 || q.ask(running)
}

func (q *quitting) request() {
	if q.agreed() {
		q.quit()
	}
}

func (q *quitting) allows(personAsked bool) bool {
	if personAsked {
		go q.request()
	}
	return !personAsked
}

func (p *Panel) Quit() { go p.quit() }

func (p *Panel) HasTray() bool { return p.hasTray() }
