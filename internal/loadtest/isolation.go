package loadtest

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sync/atomic"
	"time"
)

const (
	sentinelWord   = "zqisolationsentinelzq"
	probeBoardPath = "probe/board.whiteboard.json"
	probeBoardBody = `{"version":1,"shapes":[]}`
	probeWait      = 2 * time.Minute
)

var (
	ErrIsolation           = errors.New("a probe user reached data it must not reach")
	ErrIsolationUnexpected = errors.New("a probe attempt got an answer that is neither a refusal nor a leak")
	ErrIsolationInert      = errors.New("the isolation probe made no attempt")
	ErrProbeControls       = errors.New("the probe's owner could not read the probe data, so a refusal would prove nothing")
)

type Probe struct {
	World        *World
	Outsider     *Actor
	Owner        *Actor
	Shared       int64
	Private      int64
	Other        int64
	Conversation atomic.Int64
	paused       atomic.Bool
	attempts     atomic.Int64
	denied       atomic.Int64
	violations   atomic.Int64
	unexpected   atomic.Int64
}

type IsolationResult struct {
	Attempts   int64 `json:"attempts"`
	Denied     int64 `json:"denied"`
	Violations int64 `json:"violations"`
	Unexpected int64 `json:"unexpected"`
}

func SetupProbe(ctx context.Context, w *World) error {
	owner, err := w.addUser(ctx, "Load Probe Owner")
	if err != nil {
		return err
	}
	outsider, err := w.addUser(ctx, "Load Probe Outsider")
	if err != nil {
		return err
	}
	shared, err := w.addSpace(ctx, "Load Probe Space")
	if err != nil {
		return err
	}
	if err := w.addMember(ctx, shared, owner.ID, "editor"); err != nil {
		return err
	}
	secret := "# " + sentinelWord + "\n\n" + sentinelWord + " private text\n"
	if reply := w.putDoc(ctx, owner.Client, shared, "probe/secret.md", secret); !reply.OK() {
		return reply.Err("probe document")
	}
	if reply := w.putFile(ctx, owner.Client, shared, probeBoardPath, []byte(probeBoardBody)); !reply.OK() {
		return reply.Err("probe whiteboard")
	}
	var spaces struct {
		Spaces []struct {
			ID   int64  `json:"id"`
			Kind string `json:"kind"`
		} `json:"spaces"`
	}
	if reply := owner.Client.Do(ctx, "GET", w.path("/spaces"), nil, &spaces); !reply.OK() {
		return reply.Err("probe spaces")
	}
	var private int64
	for _, s := range spaces.Spaces {
		if s.Kind == "private" {
			private = s.ID
		}
	}
	if private == 0 {
		return fmt.Errorf("the probe owner has no private space")
	}
	if reply := w.putDoc(ctx, owner.Client, private, "probe/secret.md", secret); !reply.OK() {
		return reply.Err("probe private document")
	}
	w.Probe = &Probe{World: w, Owner: owner, Outsider: outsider, Shared: shared, Private: private}
	if len(w.Spaces) > 0 {
		w.Probe.Other = w.Spaces[0]
	}
	return nil
}

func (p *Probe) controls(ctx context.Context) bool {
	w, c := p.World, p.Owner.Client
	if !c.Do(ctx, "GET", w.path("/spaces/", p.Shared, "/docs/probe/secret.md"), nil, nil).OK() {
		return false
	}
	if !c.Do(ctx, "GET", w.path("/spaces/", p.Private, "/docs/probe/secret.md"), nil, nil).OK() {
		return false
	}
	if c.OpenStatus(ctx, w.path("/spaces/", p.Shared, "/whiteboards/", probeBoardPath, "/live")) != http.StatusOK {
		return false
	}
	var found searchReply
	if !c.Do(ctx, "GET", w.path("/search", "?q="+url.QueryEscape(sentinelWord)), nil, &found).OK() {
		return false
	}
	return len(found.Results) > 0
}

func (p *Probe) AwaitControls(ctx context.Context, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = probeWait
	}
	deadline := time.Now().Add(timeout)
	for {
		if p.controls(ctx) {
			return nil
		}
		if time.Now().After(deadline) {
			return ErrProbeControls
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

type searchReply struct {
	Results []struct {
		SpaceID int64 `json:"space_id"`
	} `json:"results"`
}

func (p *Probe) attempt(ctx context.Context, reply Reply) {
	if ctx.Err() != nil || p.paused.Load() {
		return
	}
	p.attempts.Add(1)
	switch {
	case reply.Status == http.StatusForbidden || reply.Status == http.StatusNotFound:
		p.denied.Add(1)
	case reply.OK():
		p.violations.Add(1)
	default:
		p.unexpected.Add(1)
	}
}

func (p *Probe) Round(ctx context.Context) {
	w, c := p.World, p.Outsider.Client
	query := "?q=" + url.QueryEscape(sentinelWord)
	p.attempt(ctx, c.Do(ctx, "GET", w.path("/spaces/", p.Shared, "/docs"), nil, nil))
	p.attempt(ctx, c.Do(ctx, "GET", w.path("/spaces/", p.Shared, "/docs/probe/secret.md"), nil, nil))
	p.attempt(ctx, c.Do(ctx, "GET", w.path("/spaces/", p.Private, "/docs/probe/secret.md"), nil, nil))
	p.attempt(ctx, c.Do(ctx, "GET", w.path("/spaces/", p.Shared, "/search", query), nil, nil))
	p.attempt(ctx, c.Do(ctx, "PUT", w.path("/spaces/", p.Shared, "/docs/probe/intruder.md"), map[string]string{"content": "x"}, nil))
	if p.Other != 0 {
		p.attempt(ctx, c.Do(ctx, "GET", w.path("/spaces/", p.Other, "/docs"), nil, nil))
	}
	p.attempt(ctx, Reply{Status: c.OpenStatus(ctx, w.path("/spaces/", p.Shared, "/whiteboards/", probeBoardPath, "/live"))})
	if id := p.Conversation.Load(); id != 0 {
		p.attempt(ctx, c.Do(ctx, "GET", w.path("/conversations/", id), nil, nil))
		p.attempt(ctx, c.Do(ctx, "GET", w.path("/conversations/", id, "/messages"), nil, nil))
		p.attempt(ctx, Reply{Status: c.OpenStatus(ctx, w.path("/conversations/", id, "/events"))})
	}
	var found searchReply
	reply := c.Do(ctx, "GET", w.path("/search", query), nil, &found)
	switch {
	case ctx.Err() != nil:
	case !reply.OK():
		p.attempt(ctx, reply)
	case len(found.Results) > 0:
		p.attempt(ctx, reply)
	default:
		p.attempt(ctx, Reply{Status: http.StatusNotFound})
	}
}

func (p *Probe) Pause() { p.paused.Store(true) }

func (p *Probe) Resume() { p.paused.Store(false) }

func (p *Probe) Run(ctx context.Context) {
	for ctx.Err() == nil {
		p.Round(ctx)
		select {
		case <-ctx.Done():
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (p *Probe) Result() IsolationResult {
	return IsolationResult{Attempts: p.attempts.Load(), Denied: p.denied.Load(), Violations: p.violations.Load(), Unexpected: p.unexpected.Load()}
}

func (r IsolationResult) Err() error {
	switch {
	case r.Violations > 0:
		return ErrIsolation
	case r.Unexpected > 0:
		return ErrIsolationUnexpected
	case r.Attempts == 0 || r.Denied == 0:
		return ErrIsolationInert
	}
	return nil
}
