package cliworker

import (
	"cmp"
	"context"
	"maps"
	"net/http"
	"slices"
	"time"
)

const unansweredText = "nobody answered the agent's question in time, so the turn was stopped"

type askBudget struct {
	question time.Duration
	total    time.Duration
}

func (c Config) unattendedPerUser() int { return max(1, c.MaxTurnsPerUser-1) }

func (c Config) unattendedTurns() int { return max(1, c.MaxTurns-max(1, c.MaxTurns/4)) }

func (c Config) askBudget(spec TurnSpec) *askBudget {
	if !spec.Unattended {
		return nil
	}
	if c.MaxTurnsPerUser < 2 || c.MaxTurns < 2 {
		return &askBudget{question: c.AskTimeout, total: c.AskTimeout}
	}
	return &askBudget{question: min(2*c.AskTimeout, replyWait-5*time.Minute), total: 3 * c.AskTimeout}
}

func (w *Worker) hasSlot(t *Turn) bool {
	id := t.acct.id
	if w.running >= w.cfg.MaxTurns || w.perUser[id] >= w.cfg.MaxTurnsPerUser {
		return false
	}
	if t.asks == nil {
		return true
	}
	all := 0
	for _, n := range w.unattended {
		all += n
	}
	return all < w.cfg.unattendedTurns() && w.unattended[id] < w.cfg.unattendedPerUser()
}

func (w *Worker) countUnattended(t *Turn, by int) {
	if t.asks == nil {
		return
	}
	if w.unattended == nil {
		w.unattended = map[string]int{}
	}
	if w.unattended[t.acct.id] += by; w.unattended[t.acct.id] <= 0 {
		delete(w.unattended, t.acct.id)
	}
}

func (t *Turn) startAsking(p *pending, def time.Duration) time.Duration {
	if t.asks == nil {
		return def
	}
	now := time.Now()
	if len(t.pending) == 0 {
		t.waitSince = now
	}
	left := max(0, min(t.asks.question, t.asks.total-t.waited-now.Sub(t.waitSince)))
	until := now.Add(left).UTC()
	p.req.ExpiresAt = &until
	return left
}

func (t *Turn) stopAsking() {
	if t.waitSince.IsZero() || len(t.pending) > 0 {
		return
	}
	t.waited += time.Since(t.waitSince)
	t.waitSince = time.Time{}
}

func (t *Turn) waitedFor() time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.waitSince.IsZero() {
		return t.waited
	}
	return t.waited + time.Since(t.waitSince)
}

func (t *Turn) expire(p *pending) (answered, allow bool) {
	t.mu.Lock()
	select {
	case allow = <-p.answer:
		t.mu.Unlock()
		return true, allow
	default:
	}
	p.over = true
	if t.asks == nil {
		t.approvalExpired = true
		t.mu.Unlock()
		return false, false
	}
	ends := !t.done && !t.stopping
	if ends {
		t.approvalExpired, t.stopping = true, true
		t.unanswered = t.openQuestions()
		for _, q := range t.pending {
			q.over = true
		}
	}
	t.mu.Unlock()
	if ends {
		t.cancel()
	}
	return false, false
}

const maxOpenQuestions = 8

type Question struct {
	Tool     string     `json:"tool"`
	Kind     ActionKind `json:"kind,omitempty"`
	Input    string     `json:"input,omitempty"`
	InputCut bool       `json:"input_cut,omitempty"`
}

func (t *Turn) openQuestions() []Question {
	open := slices.SortedFunc(maps.Values(t.pending), func(a, b *pending) int {
		return cmp.Or(a.req.AskedAt.Compare(b.req.AskedAt), cmp.Compare(a.req.ID, b.req.ID))
	})
	var out []Question
	for _, p := range open[:min(len(open), maxOpenQuestions)] {
		out = append(out, Question{Tool: p.req.Tool, Kind: p.req.Kind, Input: p.req.Input, InputCut: p.req.InputCut})
	}
	return out
}

type AskWait struct {
	Since    *time.Time `json:"since,omitempty"`
	Until    *time.Time `json:"until,omitempty"`
	WaitedMS int64      `json:"waited_ms"`
	Expired  bool       `json:"expired,omitempty"`
	Asked    []Question `json:"asked,omitempty"`
}

func (t *Turn) AskWait(context.Context) (AskWait, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := AskWait{WaitedMS: t.waited.Milliseconds(), Expired: t.asks != nil && t.approvalExpired, Asked: t.unanswered}
	if !out.Expired {
		out.Asked = t.openQuestions()
	}
	if t.waitSince.IsZero() {
		return out, nil
	}
	since := t.waitSince.UTC()
	out.Since = &since
	for _, p := range t.pending {
		if at := p.req.ExpiresAt; at != nil && (out.Until == nil || at.Before(*out.Until)) {
			out.Until = at
		}
	}
	return out, nil
}

func (t *RemoteTurn) AskWait(ctx context.Context) (AskWait, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var info turnInfo
	if err := t.c.do(ctx, t.spec.Account(), http.MethodGet, turnPath(t.spec.Account(), t.spec.ID, ""), nil, &info); err != nil {
		return AskWait{}, err
	}
	return info.Wait, nil
}
