package loadtest

import (
	"context"
	"fmt"
	"net/url"
	"sync/atomic"
	"time"
)

const sentinelWord = "zqisolationsentinelzq"

type Probe struct {
	World      *World
	Outsider   *Actor
	Shared     int64
	Private    int64
	Other      int64
	attempts   atomic.Int64
	violations atomic.Int64
}

type IsolationResult struct {
	Attempts   int64 `json:"attempts"`
	Violations int64 `json:"violations"`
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
	_ = w.putDoc(ctx, owner.Client, shared, "probe/board.whiteboard.json", `{"version":1,"shapes":[]}`)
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
	w.Probe = &Probe{World: w, Outsider: outsider, Shared: shared, Private: private}
	if len(w.Spaces) > 0 {
		w.Probe.Other = w.Spaces[0]
	}
	return nil
}

func (p *Probe) denied(reply Reply) {
	if reply.Status == 0 {
		return
	}
	p.attempts.Add(1)
	if reply.OK() {
		p.violations.Add(1)
	}
}

func (p *Probe) Round(ctx context.Context) {
	w, c := p.World, p.Outsider.Client
	query := "?q=" + url.QueryEscape(sentinelWord)
	p.denied(c.Do(ctx, "GET", w.path("/spaces/", p.Shared, "/docs"), nil, nil))
	p.denied(c.Do(ctx, "GET", w.path("/spaces/", p.Shared, "/docs/probe/secret.md"), nil, nil))
	p.denied(c.Do(ctx, "GET", w.path("/spaces/", p.Private, "/docs/probe/secret.md"), nil, nil))
	p.denied(c.Do(ctx, "GET", w.path("/spaces/", p.Shared, "/search", query), nil, nil))
	p.denied(c.Do(ctx, "PUT", w.path("/spaces/", p.Shared, "/docs/probe/intruder.md"), map[string]string{"content": "x"}, nil))
	if p.Other != 0 {
		p.denied(c.Do(ctx, "GET", w.path("/spaces/", p.Other, "/docs"), nil, nil))
	}
	if status := c.OpenStatus(ctx, w.path("/spaces/", p.Shared, "/whiteboards/probe/board.whiteboard.json/live")); status != 0 {
		p.denied(Reply{Status: status})
	}
	var found struct {
		Results []struct {
			SpaceID int64 `json:"space_id"`
		} `json:"results"`
	}
	if reply := c.Do(ctx, "GET", w.path("/search", query), nil, &found); reply.OK() {
		p.attempts.Add(1)
		if len(found.Results) > 0 {
			p.violations.Add(1)
		}
	}
}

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
	return IsolationResult{Attempts: p.attempts.Load(), Violations: p.violations.Load()}
}
