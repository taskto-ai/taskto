package readiness

import (
	"context"
	"sync"
	"time"
)

const (
	DefaultAttempts = 3
	DefaultBackoff  = time.Second
)

type Retry struct {
	Attempts int
	Backoff  time.Duration
	Sleep    func(ctx context.Context, d time.Duration) error
}

func (r Retry) Do(ctx context.Context, fn func(ctx context.Context) error) error {
	attempts, backoff, sleep := r.Attempts, r.Backoff, r.Sleep
	if attempts < 1 {
		attempts = DefaultAttempts
	}
	if backoff <= 0 {
		backoff = DefaultBackoff
	}
	if sleep == nil {
		sleep = wait
	}
	var err error
	for attempt := 1; ; attempt++ {
		if err = fn(ctx); err == nil || ctx.Err() != nil || attempt >= attempts {
			return err
		}
		if sleepErr := sleep(ctx, backoff); sleepErr != nil {
			return err
		}
		backoff *= 2
	}
}

func wait(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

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
	if len(t.pending) == 0 {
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
	s := Status{Ready: len(t.pending) == 0}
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
	if len(t.pending) != 0 {
		return 0, false
	}
	return t.readyIn, true
}
