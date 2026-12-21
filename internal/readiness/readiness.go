package readiness

import (
	"sync"
	"time"
)

type Task string

const (
	KnowledgeCounters  Task = "knowledge_counters"
	SearchSync         Task = "search_sync"
	WhiteboardRecovery Task = "whiteboard_recovery"
)

func StartTasks() []Task {
	return []Task{KnowledgeCounters, SearchSync, WhiteboardRecovery}
}

type Status struct {
	Ready   bool
	Warming []Task
	Failed  []Task
}

type Tracker struct {
	mu      sync.Mutex
	order   []Task
	pending map[Task]bool
	failed  map[Task]bool
	started time.Time
	now     func() time.Time
	readyIn time.Duration
	onReady func(time.Duration)
}

func New(now func() time.Time, tasks ...Task) *Tracker {
	if now == nil {
		now = time.Now
	}
	t := &Tracker{
		order:   append([]Task(nil), tasks...),
		pending: make(map[Task]bool, len(tasks)),
		failed:  map[Task]bool{},
		started: now(),
		now:     now,
	}
	for _, task := range tasks {
		t.pending[task] = true
	}
	return t
}

func (t *Tracker) Done(task Task, err error) {
	if t == nil {
		return
	}
	t.mu.Lock()
	if !t.pending[task] {
		t.mu.Unlock()
		return
	}
	delete(t.pending, task)
	if err != nil {
		t.failed[task] = true
	}
	var announce func(time.Duration)
	if len(t.pending) == 0 && len(t.failed) == 0 {
		t.readyIn = t.now().Sub(t.started)
		announce = t.onReady
	}
	readyIn := t.readyIn
	t.mu.Unlock()
	if announce != nil {
		announce(readyIn)
	}
}

func (t *Tracker) OnReady(fn func(time.Duration)) {
	t.mu.Lock()
	t.onReady = fn
	t.mu.Unlock()
}

func (t *Tracker) Status() Status {
	if t == nil {
		return Status{Ready: true}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s := Status{Ready: len(t.pending) == 0 && len(t.failed) == 0}
	for _, task := range t.order {
		switch {
		case t.pending[task]:
			s.Warming = append(s.Warming, task)
		case t.failed[task]:
			s.Failed = append(s.Failed, task)
		}
	}
	return s
}

func (t *Tracker) ReadyAfter() (time.Duration, bool) {
	if t == nil {
		return 0, true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.pending) != 0 || len(t.failed) != 0 {
		return 0, false
	}
	return t.readyIn, true
}
