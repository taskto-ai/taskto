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
	end      func(agreed bool)
}

func (q *ending) answer() (goesOn, agreed bool) {
	if !q.question.begin() {
		return false, false
	}
	defer q.question.finish()
	running := q.running()
	if atWork(running) == 0 {
		return true, false
	}
	yes := q.ask(running)
	return yes, yes && atWork(running) > jobsOf(running)
}

func (q *ending) request() {
	if goesOn, agreed := q.answer(); goesOn {
		q.end(agreed)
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
