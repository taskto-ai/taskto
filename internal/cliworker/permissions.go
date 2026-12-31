package cliworker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

type Permissions string

const (
	Ask      Permissions = "ask"
	AllowAll Permissions = "allow_all"
)

func (p Permissions) Valid() bool { return p == "" || p == Ask || p == AllowAll }

const (
	PermissionAsked   = "asked"
	PermissionAllowed = "allowed"
	PermissionDenied  = "denied"
)

type Permission struct {
	ID     string `json:"id"`
	Tool   string `json:"tool"`
	Input  string `json:"input,omitempty"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

type PermissionRequest struct {
	ID       string     `json:"id"`
	Turn     string     `json:"turn"`
	CLI      CLI        `json:"cli"`
	Tool     string     `json:"tool"`
	Kind     ActionKind `json:"kind,omitempty"`
	Input    string     `json:"input,omitempty"`
	InputCut bool       `json:"input_cut,omitempty"`
	AskedAt  time.Time  `json:"asked_at"`

	Class        string     `json:"class,omitempty"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
	fromComputer bool
}

func (q PermissionRequest) TasktoInput() (string, json.RawMessage) {
	if q.fromComputer || q.Kind != "" && q.Kind != ActionOther {
		return "", nil
	}
	name, raw := q.Tool, json.RawMessage(q.Input)
	if q.CLI == OpenCode {
		name = openCodeToolName(name)
	}
	if name == "use_tool" {
		var call useToolCall
		if q.CLI != Grok || decodeStrictBytes(raw, &call) != nil || !strings.HasPrefix(call.ToolName, toolsServer+"__") {
			return "", nil
		}
		name, raw = call.ToolName, call.ToolInput
	}
	tool, ok := taskTool(name, "")
	if !ok || checkKeys(raw, nil) != nil {
		return "", nil
	}
	return tool, raw
}

var ErrNoPermission = errors.New("no such permission question is waiting")

type pending struct {
	req      PermissionRequest
	answer   chan bool
	settled  chan struct{}
	over     bool
	followed bool
}

const maxPermissionInput = 2 << 10

func InputWasCut(input string) bool {
	return len(input) > maxPermissionInput-8 && len(input) <= maxPermissionInput && strings.HasSuffix(input, "…")
}

func (w *Worker) ask(t *Turn, tool, input string) (bool, string) {
	return w.askContext(context.Background(), t, tool, input, hookActionKind(tool))
}

func (w *Worker) askContext(ctx context.Context, t *Turn, tool, input string, kind ActionKind) (bool, string) {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	name := tool
	if t.spec.CLI == OpenCode {
		name = openCodeToolName(name)
	}
	if _, ours := taskTool(name, input); t.work != nil || kind != ActionCommand && !ours {
		input = cut(input, maxPermissionInput)
	}
	p := &pending{
		req: PermissionRequest{
			ID: hex.EncodeToString(b), Turn: t.spec.ID, CLI: t.spec.CLI,
			Tool: cut(tool, 200), Kind: kind, Input: input, AskedAt: time.Now().UTC(),
		},
		answer: make(chan bool, 1),
	}
	if ctx.Err() != nil {
		return false, "the turn has ended"
	}
	wait, ok := t.addPending(p, w.cfg.AskTimeout)
	if !ok {
		return false, "the turn has ended"
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	var allow, followed bool
	var reason string
	select {
	case allow = <-p.answer:
		followed, reason = true, answered(allow)
	case <-t.ended:
		reason = "the turn has ended"
	case <-ctx.Done():
		reason = "the turn has ended"
	case <-timer.C:
		reason = "nobody answered in " + wait.Round(time.Millisecond).String()
		if in, yes := t.expire(p); in {
			allow, followed, reason = yes, true, answered(yes)
		}
	}
	if ctx.Err() != nil || t.isStopping() {
		allow, followed, reason = false, false, "the turn has ended"
	}
	p.followed = followed
	t.removePending(p, allow, reason)
	return allow, reason
}

func answered(allow bool) string {
	if allow {
		return ""
	}
	return "the user denied it"
}

func (t *Turn) addPending(p *pending, def time.Duration) (time.Duration, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done || t.stopping {
		return 0, false
	}
	wait := t.startAsking(p, def)
	if t.pending == nil {
		t.pending = map[string]*pending{}
	}
	p.settled = make(chan struct{})
	t.pending[p.req.ID] = p
	if t.room() {
		t.push(Event{Type: EventPermission, Permission: &Permission{ID: p.req.ID, Tool: p.req.Tool, Input: cut(p.req.Input, maxPermissionInput), Status: PermissionAsked}})
	}
	return wait, true
}

func (t *Turn) removePending(p *pending, allowed bool, reason string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	p.over = true
	close(p.settled)
	delete(t.pending, p.req.ID)
	t.stopAsking()
	if t.done || !t.room() {
		return
	}
	status := PermissionDenied
	if allowed {
		status = PermissionAllowed
	}
	t.push(Event{Type: EventPermission, Permission: &Permission{ID: p.req.ID, Tool: p.req.Tool, Status: status, Reason: reason}})
}

func (w *Worker) Permissions(a cliowner.Account, conversation int64) []PermissionRequest {
	out := []PermissionRequest{}
	for _, t := range w.turnsOf(a, conversation) {
		t.mu.Lock()
		for _, p := range t.pending {
			out = append(out, p.req)
		}
		t.mu.Unlock()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AskedAt.Before(out[j].AskedAt) })
	return out
}

func (w *Worker) Answer(a cliowner.Account, conversation int64, id string, allow bool) error {
	for _, t := range w.turnsOf(a, conversation) {
		if p, asked := t.claimAnswer(id, allow, time.Time{}); asked {
			return p.outcome()
		}
	}
	return ErrNoPermission
}

func (p *pending) outcome() error {
	if p == nil {
		return ErrNoPermission
	}
	<-p.settled
	if !p.followed {
		return ErrNoPermission
	}
	return nil
}

func (t *Turn) claimAnswer(id string, allow bool, until time.Time) (claimed *pending, asked bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	p, asked := t.pending[id]
	if !asked || p.over || t.done || t.stopping || t.anyExpired(time.Now()) {
		return nil, asked
	}
	if allow && t.spec.AwaitsStart && !time.Now().Before(until) {
		return nil, true
	}
	p.over = true
	p.answer <- allow
	return p, true
}

func (t *Turn) anyExpired(now time.Time) bool {
	for _, p := range t.pending {
		if !p.over && p.req.ExpiresAt != nil && !now.Before(*p.req.ExpiresAt) {
			return true
		}
	}
	return false
}

func (w *Worker) turnsOf(a cliowner.Account, conversation int64) []*Turn {
	if w.retired(a.Identity) {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []*Turn
	for _, t := range w.turns {
		if t.acct.id == a.Identity && t.spec.User == a.User && t.spec.Conversation == conversation {
			out = append(out, t)
		}
	}
	return out
}
