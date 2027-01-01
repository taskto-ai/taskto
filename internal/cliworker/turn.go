package cliworker

import (
	"context"
	"os"
	"slices"
	"sync"
	"time"
)

const maxLogBytes = 4 << 20

type Turn struct {
	spec   TurnSpec
	acct   account
	cancel context.CancelFunc

	toolsRelease func()
	toolsOnce    sync.Once

	mu       sync.Mutex
	events   []Event
	size     int
	full     bool
	done     bool
	revoked  bool
	changed  chan struct{}
	ended    chan struct{}
	sessions map[string]bool
	unnamed  bool
	pending  map[string]*pending

	unanswered []Question

	gates    []*launchGate
	launched bool

	asks      *askBudget
	waitSince time.Time
	waited    time.Duration

	work            *os.File
	dir             string
	fallback        string
	pgid            int
	reported        int
	ttl             time.Duration
	timed           bool
	approvalExpired bool
	stopping        bool
	released        bool
	began           time.Time

	endedHere bool
	told      chan struct{}
	toldOnce  sync.Once
}

type turnOpts struct {
	work     *os.File
	dir      string
	fallback string
	notice   string
	bind     func() error
	tools    func() (Tools, func(), error)
	deadline time.Time
	ttl      time.Duration
}

func (t *Turn) setGroup(pgid int) {
	t.mu.Lock()
	t.pgid = pgid
	t.mu.Unlock()
}

func (t *Turn) releaseGroup() {
	t.mu.Lock()
	t.released = true
	t.mu.Unlock()
}

func (t *Turn) group() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.pgid
}

func (t *Turn) markReported() {
	t.mu.Lock()
	t.reported++
	t.mu.Unlock()
}

func (t *Turn) closeWork() {
	if t.work != nil {
		_ = t.work.Close()
	}
}

func (t *Turn) mayRetry(cli CLI) bool {
	if t.work == nil {
		return true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if cli == Codex {
		return t.reported == 0
	}
	return t.fallback != ""
}

func (t *Turn) freshSession() string {
	if t.fallback != "" {
		return t.fallback
	}
	return newUUID()
}

func (t *Turn) startSessionLocked(id string) {
	t.unnamed = id == ""
	t.addSessionLocked(id)
}

func (t *Turn) addSession(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.addSessionLocked(id)
}

func (t *Turn) addSessionLocked(id string) {
	if id == "" {
		return
	}
	if t.sessions == nil {
		t.sessions = map[string]bool{}
	}
	t.sessions[id] = true
	t.unnamed = false
}

func (t *Turn) running(session string) (running, hasSession, unnamed bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return !t.done, t.sessions[session], t.unnamed
}

func (t *Turn) Spec() TurnSpec { return t.spec }

func (t *Turn) Over() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.done || t.revoked
}

func (t *Turn) revoke() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.revoked = true
}

func (t *Turn) stop() {
	t.markStopping()
	t.cancel()
}

func (t *Turn) markStopping() {
	t.mu.Lock()
	t.stopping = true
	t.mu.Unlock()
}

func (t *Turn) isStopping() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stopping
}

func (t *Turn) limit(def time.Duration) time.Duration {
	if t.timed {
		return t.ttl
	}
	return def
}

func (t *Turn) emit(e Event) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done {
		return
	}
	t.append(e)
}

func (t *Turn) room() bool {
	return t.work == nil || len(t.events) < NodeMaxTurnEvents-1
}

func (t *Turn) append(e Event) {
	if !t.room() {
		return
	}
	if t.work != nil {
		e.Text = cut(e.Text, maxEventText)
		var ok bool
		if e, ok = nodeSafe(e); !ok {
			return
		}
	}
	switch {
	case e.Type == EventText || e.Type == EventThinking || e.Type == EventTool || e.Type == EventNotice && t.work != nil:
		n := len(e.Text)
		if e.Tool != nil {
			n += len(e.Tool.Input) + len(e.Tool.Output)
		}
		if t.full || t.size+n > maxLogBytes {
			if !t.full {
				t.full = true
				t.push(Event{Type: EventNotice, Text: "this turn's output is too long to show in full: the rest is in the CLI's own session"})
			}
			return
		}
		t.size += n
	}
	t.push(e)
}

func nodeSafe(e Event) (Event, bool) {
	switch {
	case e.Type == EventSession:
		return e, sessionPattern.MatchString(e.Session)
	case e.Type == EventTool && e.Tool != nil:
		c := *e.Tool
		c.ID, c.Name, c.Status = cut(c.ID, maxToolField), cut(c.Name, maxToolField), cut(c.Status, maxToolField)
		c.Input, c.Output = cut(c.Input, maxToolText), cut(c.Output, maxToolText)
		e.Tool = &c
	case e.Type == EventPermission && e.Permission != nil:
		c := *e.Permission
		c.ID, c.Tool = cut(c.ID, maxToolField), cut(c.Tool, maxToolField)
		c.Input, c.Reason = cut(c.Input, maxToolText), cut(c.Reason, maxToolText)
		e.Permission = &c
	case e.Type == EventUsage:
		e.Limits = slices.Clone(e.Limits)
		for i, l := range e.Limits {
			if l.ResetsAt != nil && (l.ResetsAt.Year() < 0 || l.ResetsAt.Year() > 9999) {
				e.Limits[i].ResetsAt = nil
			}
		}
	}
	return e, true
}

func (t *Turn) push(e Event) {
	e.Seq = len(t.events) + 1
	t.events = append(t.events, e)
	close(t.changed)
	t.changed = make(chan struct{})
}

func (t *Turn) revokeTools() {
	t.toolsOnce.Do(func() {
		if t.toolsRelease != nil {
			t.toolsRelease()
		}
	})
}

func (t *Turn) finish(done Event) {
	t.revokeTools()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done {
		return
	}
	done.Type = EventDone
	done.ApprovalExpired = t.approvalExpired
	if t.asks != nil && t.approvalExpired {
		done.Status, done.Text = StatusFailed, unansweredText
	}
	if t.endedHere && done.Status != StatusOK {
		done.Status, done.Text = StatusStopped, StoppedOnComputer
	}
	t.push(done)
	t.done = true
	clear(t.pending)
	t.stopAsking()
	close(t.ended)
	t.cancel()
}

func (t *Turn) Events(after int) (events []Event, done bool, more <-chan struct{}) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if after < 0 {
		after = 0
	}
	if after < len(t.events) {
		events = append([]Event(nil), t.events[after:]...)
	}
	return events, t.done, t.changed
}

func (t *Turn) Wait(ctx context.Context, after int) ([]Event, bool, error) {
	for {
		events, done, more := t.Events(after)
		if len(events) > 0 || done {
			return events, done, nil
		}
		select {
		case <-more:
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}
}
