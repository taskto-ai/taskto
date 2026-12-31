package cliworker

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

const (
	NodeMaxTurnEvents = 20000
	NodeMaxTurnText   = 8 << 20
	maxTokenCount     = 1 << 40
	maxLimitsPerEvent = 8
	maxLimitText      = 200
	maxToolField      = 256
	reservedApproval  = "na_"
)

var (
	ErrEventPage    = fmt.Errorf("%w: an events page", ErrBadReply)
	ErrTurnTooLarge = errors.New("the computer sent more than a turn may")
)

var limitWindows = map[string]bool{
	"plan": true, "unknown": true, "primary": true, "secondary": true, "five_hour": true,
	"seven_day": true, "seven_day_opus": true, "seven_day_sonnet": true, "overage": true,
}

var eventTypes = map[EventType]bool{
	EventSession: true, EventText: true, EventThinking: true, EventTool: true, EventUsage: true,
	EventNotice: true, EventPermission: true, EventLoginRequired: true, EventDone: true,
}

var doneStatuses = map[Status]bool{StatusOK: true, StatusFailed: true, StatusLoginRequired: true, StatusStopped: true}

type NodeEventGuard struct {
	cli      CLI
	session  string
	fallback string
	now      func() time.Time

	mu         sync.Mutex
	counted    int
	events     int
	text       int
	sessionSeq int
	codexID    string
	doneSeq    int
	dropped    int
}

func NewNodeEventGuard(cli CLI, session, fallback string, now func() time.Time) *NodeEventGuard {
	if now == nil {
		now = time.Now
	}
	return &NodeEventGuard{cli: cli, session: session, fallback: fallback, now: now}
}

func (g *NodeEventGuard) Dropped() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.dropped
}

func (g *NodeEventGuard) Page(after int, p NodeEventsPage) ([]Event, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := checkPageShape(after, p); err != nil {
		return nil, err
	}
	out := make([]Event, 0, len(p.Events))
	events, text, dropped := 0, 0, 0
	pin := codexPin{seq: g.sessionSeq, id: g.codexID}
	for _, e := range p.Events {
		kept, ok, err := g.event(e, &pin)
		if err != nil {
			return nil, err
		}
		if e.Seq > g.counted {
			events++
			text += len(e.Text)
			if !ok {
				dropped++
			}
		}
		if ok {
			out = append(out, kept)
		}
	}
	if g.events+events > NodeMaxTurnEvents || g.text+text > NodeMaxTurnText {
		return nil, ErrTurnTooLarge
	}
	if n := len(p.Events); n > 0 && p.Events[n-1].Seq > g.counted {
		g.counted = p.Events[n-1].Seq
		g.events += events
		g.text += text
		g.dropped += dropped
		g.sessionSeq, g.codexID = pin.seq, pin.id
		if p.Done && g.doneSeq == 0 {
			g.doneSeq = g.counted
		}
	}
	return out, nil
}

func checkPageShape(after int, p NodeEventsPage) error {
	if len(p.Events) > NodePageEvents {
		return fmt.Errorf("%w: too many events", ErrEventPage)
	}
	if p.Done && len(p.Events) == 0 {
		return fmt.Errorf("%w: finished with no done event", ErrEventPage)
	}
	for i, e := range p.Events {
		if e.Seq != after+1+i {
			return fmt.Errorf("%w: sequence numbers are not contiguous", ErrEventPage)
		}
		last := i == len(p.Events)-1
		if (e.Type == EventDone) != (p.Done && last) {
			return fmt.Errorf("%w: a done event must be the last of a finished page and alone", ErrEventPage)
		}
	}
	return nil
}

type codexPin struct {
	seq int
	id  string
}

func (g *NodeEventGuard) event(e Event, pin *codexPin) (Event, bool, error) {
	if g.doneSeq != 0 && e.Seq > g.doneSeq {
		return Event{}, false, fmt.Errorf("%w: events after done", ErrEventPage)
	}
	if g.doneSeq != 0 && (e.Type == EventDone) != (e.Seq == g.doneSeq) {
		return Event{}, false, fmt.Errorf("%w: the finished page changed", ErrEventPage)
	}
	if !eventTypes[e.Type] {
		return Event{}, false, nil
	}
	if len(e.Text) > maxEventText || len(e.Note) > maxEventText {
		return Event{}, false, fmt.Errorf("%w: a text is too long", ErrEventPage)
	}
	out := Event{Seq: e.Seq, Type: e.Type, Text: e.Text}
	switch e.Type {
	case EventSession:
		if !g.sessionOK(e, pin) {
			return Event{}, false, nil
		}
		out.Session = e.Session
	case EventTool:
		tool, err := checkTool(e.Tool)
		if err != nil {
			return Event{}, false, err
		}
		out.Tool = tool
	case EventPermission:
		perm, ok, err := checkPermission(e.Permission)
		if err != nil || !ok {
			return Event{}, false, err
		}
		out.Permission = perm
	case EventUsage:
		out.Tokens = clampTokens(e.Tokens)
		out.Last = clampLast(e.Last)
		out.Model = reportedModel(e.Model)
		out.Limits = g.checkLimits(e.Limits)
	case EventDone:
		if !doneStatuses[e.Status] {
			return Event{}, false, fmt.Errorf("%w: an unknown status", ErrEventPage)
		}
		out.Status = e.Status
		out.ApprovalExpired = e.ApprovalExpired
		if e.Exit != nil && *e.Exit >= -1 && *e.Exit <= 255 {
			exit := *e.Exit
			out.Exit = &exit
		}
	}
	return out, true, nil
}

func (g *NodeEventGuard) sessionOK(e Event, pin *codexPin) bool {
	if !sessionPattern.MatchString(e.Session) {
		return false
	}
	if g.cli == Codex {
		if pin.seq != 0 && (pin.seq != e.Seq || pin.id != e.Session) {
			return false
		}
		if e.Seq > g.counted {
			pin.seq, pin.id = e.Seq, e.Session
		}
		return true
	}
	return e.Session == g.session || (g.fallback != "" && e.Session == g.fallback)
}

func checkTool(t *Tool) (*Tool, error) {
	if t == nil {
		return nil, fmt.Errorf("%w: a tool event with no tool", ErrEventPage)
	}
	if len(t.ID) > maxToolField || len(t.Name) > maxToolField || len(t.Status) > maxToolField || len(t.Input) > maxToolText || len(t.Output) > maxToolText {
		return nil, fmt.Errorf("%w: a tool field is too long", ErrEventPage)
	}
	return &Tool{ID: t.ID, Name: t.Name, Input: t.Input, Status: t.Status, Output: t.Output}, nil
}

func checkPermission(p *Permission) (*Permission, bool, error) {
	if p == nil {
		return nil, false, fmt.Errorf("%w: a permission event with no permission", ErrEventPage)
	}
	if len(p.ID) > maxToolField || len(p.Tool) > maxToolField || len(p.Input) > maxToolText || len(p.Reason) > maxToolText {
		return nil, false, fmt.Errorf("%w: a permission field is too long", ErrEventPage)
	}
	if strings.HasPrefix(p.ID, reservedApproval) {
		return nil, false, nil
	}
	c := *p
	return &c, true, nil
}

func clampTokens(t *Tokens) *Tokens {
	if t == nil {
		return nil
	}
	clamp := func(n int64) int64 { return min(max(n, 0), maxTokenCount) }
	clamped := func(n *int64) *int64 {
		if n == nil {
			return nil
		}
		return Count(clamp(*n))
	}
	return &Tokens{Input: clamp(t.Input), Output: clamp(t.Output), CacheRead: clamped(t.CacheRead), CacheWrite: clamped(t.CacheWrite)}
}

func clampLast(t *Tokens) *Tokens {
	c := clampTokens(t)
	if c == nil {
		return nil
	}
	c.Output = 0
	return c
}

func (g *NodeEventGuard) checkLimits(in []Limit) []Limit {
	var out []Limit
	now := g.now()
	for _, l := range in {
		if len(out) == maxLimitsPerEvent {
			break
		}
		if !limitWindows[l.Window] || len(l.Status) > maxLimitText || len(l.Detail) > maxLimitText {
			continue
		}
		if l.UsedPercent != nil {
			pct := min(max(*l.UsedPercent, 0), 100)
			l.UsedPercent = &pct
		}
		if l.ResetsAt != nil && (l.ResetsAt.Before(now.Add(-24*time.Hour)) || l.ResetsAt.After(now.Add(60*24*time.Hour))) {
			l.ResetsAt = nil
		}
		l.WindowMinutes = min(max(l.WindowMinutes, 0), 60*24*60)
		out = append(out, l)
	}
	return out
}

func CleanNodePermissions(in []PermissionRequest) ([]PermissionRequest, error) {
	if len(in) > NodeMaxListed {
		return nil, fmt.Errorf("%w: too many questions", ErrBadReply)
	}
	seen := map[string]bool{}
	out := make([]PermissionRequest, 0, len(in))
	for _, r := range in {
		if strings.HasPrefix(r.ID, reservedApproval) || seen[r.ID] {
			continue
		}
		if r.ID == "" || len(r.ID) > maxToolField || len(r.Tool) > maxToolField || !r.Kind.Valid() || len(r.Input) > maxToolText || !turnIDPattern.MatchString(r.Turn) {
			return nil, fmt.Errorf("%w: a question", ErrBadReply)
		}
		seen[r.ID] = true
		r.Class, r.ExpiresAt = "", nil
		r.fromComputer = true
		out = append(out, r)
	}
	return out, nil
}
