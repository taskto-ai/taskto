package cliworker

import (
	"context"
	"errors"
	"net/http"
	"os/exec"
	"sort"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

const (
	awaitingPath   = "/awaiting-turns"
	knownTurnsPath = "/known-turns"
	markPath       = "/mark"
	markLife       = 2 * time.Second
	endWait        = 2 * time.Second
	stoppedTurnTTL = time.Hour
)

var (
	ErrNotAwaiting = errors.New("this turn is not waiting for its start")
	errUnconfirmed = errors.New("the server did not confirm the start")
)

type launchGate struct {
	until    time.Time
	granted  chan struct{}
	decided  chan struct{}
	launched bool
}

type Mark struct {
	Boot   string        `json:"boot"`
	At     time.Duration `json:"at"`
	WebOff bool          `json:"web_off,omitempty"`
}

type Authorization struct {
	Launch   int    `json:"launch,omitempty"`
	Question string `json:"question,omitempty"`
	Mark     Mark   `json:"mark"`
}

func (w *Worker) Mark() Mark { return Mark{Boot: w.markBoot, At: time.Since(w.born), WebOff: true} }

func (w *Worker) goodUntil(m Mark) time.Time {
	if m.Boot != w.markBoot || m.At > time.Since(w.born) {
		return time.Time{}
	}
	return w.born.Add(m.At + markLife)
}

func (t *Turn) openGate() *launchGate {
	t.mu.Lock()
	defer t.mu.Unlock()
	g := &launchGate{granted: make(chan struct{}), decided: make(chan struct{})}
	t.gates = append(t.gates, g)
	t.push(Event{Type: EventReady, Launch: len(t.gates)})
	return g
}

func (g *launchGate) wait(ctx context.Context, limit time.Duration) error {
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-g.granted:
		return nil
	case <-ctx.Done():
		return ErrStopped
	case <-timer.C:
		return errUnconfirmed
	}
}

func (w *Worker) launchTurn(ctx context.Context, t *Turn, session string, cmd *exec.Cmd) error {
	var g *launchGate
	if t.spec.AwaitsStart {
		g = t.openGate()
		defer close(g.decided)
		if err := g.wait(ctx, w.cfg.StartTimeout); err != nil {
			t.closeGate(g)
			return err
		}
	}
	if pause := launchPauseForTest; pause != nil {
		pause()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.revoked {
		return ErrRevoked
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case t.stopping || t.done:
		return ErrStopped
	case g != nil && !time.Now().Before(g.until):
		return errUnconfirmed
	}
	if err := w.startProcess(cmd); err != nil {
		return err
	}
	t.startSessionLocked(session)
	t.launched = true
	if g != nil {
		g.launched = true
	}
	return nil
}

func (t *Turn) closeGate(g *launchGate) {
	t.mu.Lock()
	defer t.mu.Unlock()
	g.until = time.Time{}
	select {
	case <-g.granted:
	default:
		close(g.granted)
	}
}

func (t *Turn) grant(number int, until time.Time) (*launchGate, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if number < 1 || number > len(t.gates) {
		return nil, false
	}
	g := t.gates[number-1]
	select {
	case <-g.granted:
		return g, true
	default:
	}
	if t.stopping || t.done || !time.Now().Before(until) {
		return nil, false
	}
	g.until = until
	close(g.granted)
	return g, true
}

func (w *Worker) BeginTurnOf(ctx context.Context, a cliowner.Account, id string, launch int, m Mark) error {
	t, ok := w.TurnOf(a, id)
	if !ok {
		return ErrNotAwaiting
	}
	g, ok := t.grant(launch, w.goodUntil(m))
	if !ok {
		return ErrNotAwaiting
	}
	select {
	case <-g.decided:
	case <-ctx.Done():
		return ctx.Err()
	}
	if !g.launched {
		return ErrNotAwaiting
	}
	return nil
}

func (w *Worker) AllowQuestionOf(a cliowner.Account, id, question string, m Mark) error {
	t, ok := w.TurnOf(a, id)
	if !ok {
		return ErrNoPermission
	}
	p, _ := t.claimAnswer(question, true, w.goodUntil(m))
	return p.outcome()
}

type turnKey struct{ identity, id string }

func (w *Worker) barTurn(k turnKey) {
	now := time.Now()
	if w.stoppedTurns == nil {
		w.stoppedTurns = map[turnKey]time.Time{}
	}
	for old, at := range w.stoppedTurns {
		if now.Sub(at) > stoppedTurnTTL {
			delete(w.stoppedTurns, old)
		}
	}
	w.stoppedTurns[k] = now
}

func (w *Worker) barredTurn(k turnKey) bool {
	_, barred := w.stoppedTurns[k]
	return barred
}

type TurnEnd struct {
	Known    bool   `json:"known"`
	Over     bool   `json:"over"`
	Launched bool   `json:"launched"`
	Status   Status `json:"status,omitempty"`
}

func (w *Worker) EndTurnOf(ctx context.Context, a cliowner.Account, id string) (TurnEnd, error) {
	w.mu.Lock()
	w.barTurn(turnKey{a.Identity, id})
	t, ok := w.turns[id]
	w.mu.Unlock()
	if !ok {
		return TurnEnd{Over: true}, nil
	}
	if t.acct.id != a.Identity || t.spec.User != a.User {
		return TurnEnd{}, ErrTurnClash
	}
	t.stop()
	timer := time.NewTimer(endWait)
	defer timer.Stop()
	select {
	case <-t.ended:
	case <-timer.C:
	case <-ctx.Done():
	}
	return t.end(), nil
}

func (t *Turn) end() TurnEnd {
	t.mu.Lock()
	defer t.mu.Unlock()
	e := TurnEnd{Known: true, Over: t.done, Launched: t.launched}
	if t.done {
		e.Status = t.events[len(t.events)-1].Status
	}
	return e
}

type KnownTurn struct {
	ID           string `json:"id"`
	User         int64  `json:"user"`
	Identity     string `json:"identity"`
	Conversation int64  `json:"conversation"`
	Over         bool   `json:"over"`
}

func (w *Worker) KnownTurns() []KnownTurn {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]KnownTurn, 0, len(w.turns))
	for id, t := range w.turns {
		out = append(out, KnownTurn{ID: id, User: t.spec.User, Identity: t.acct.id, Conversation: t.spec.Conversation, Over: t.end().Over})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (w *Worker) awaitingRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST "+awaitingPath, func(rw http.ResponseWriter, r *http.Request) {
		var spec TurnSpec
		if !decodeBody(rw, r, &spec) {
			return
		}
		if err := spec.check(); err != nil {
			refuse(rw, badRequest{err})
			return
		}
		if r.Context().Err() != nil {
			return
		}
		spec.AwaitsStart = true
		_, attached, err := w.Start(spec)
		if err != nil {
			refuse(rw, err)
			return
		}
		reply(rw, map[string]bool{"attached": attached})
	})
	authorized := func(act func(r *http.Request, v Authorization) error) http.HandlerFunc {
		return func(rw http.ResponseWriter, r *http.Request) {
			var v Authorization
			if !decodeBody(rw, r, &v) {
				return
			}
			err := act(r, v)
			if r.Context().Err() != nil {
				return
			}
			if err != nil {
				refuse(rw, err)
				return
			}
			rw.WriteHeader(http.StatusNoContent)
		}
	}
	mux.HandleFunc("POST /turns/{id}/begin", authorized(func(r *http.Request, v Authorization) error {
		return w.BeginTurnOf(r.Context(), accountOf(r, queryUser(r)), r.PathValue("id"), v.Launch, v.Mark)
	}))
	mux.HandleFunc("POST /turns/{id}/allow", authorized(func(r *http.Request, v Authorization) error {
		return w.AllowQuestionOf(accountOf(r, queryUser(r)), r.PathValue("id"), v.Question, v.Mark)
	}))
	mux.HandleFunc("POST /turns/{id}/end", func(rw http.ResponseWriter, r *http.Request) {
		a := accountOf(r, queryUser(r))
		if !a.Valid() || !turnIDPattern.MatchString(r.PathValue("id")) {
			refuse(rw, badRequest{errors.New("invalid account or turn")})
			return
		}
		end, err := w.EndTurnOf(r.Context(), a, r.PathValue("id"))
		if err != nil {
			refuse(rw, err)
			return
		}
		reply(rw, end)
	})
	mux.HandleFunc("GET "+markPath, func(rw http.ResponseWriter, _ *http.Request) { reply(rw, w.Mark()) })
	mux.HandleFunc("GET "+knownTurnsPath, func(rw http.ResponseWriter, _ *http.Request) {
		reply(rw, map[string][]KnownTurn{"turns": w.KnownTurns()})
	})
}

func (c *Remote) Mark(ctx context.Context) (Mark, error) {
	var m Mark
	err := c.do(ctx, cliowner.Account{}, http.MethodGet, markPath, nil, &m)
	return m, err
}

func (c *Remote) BeginTurn(ctx context.Context, a cliowner.Account, id string, launch int, m Mark) error {
	return c.do(ctx, a, http.MethodPost, turnPath(a, id, "/begin"), Authorization{Launch: launch, Mark: m}, nil)
}

func (c *Remote) AllowQuestion(ctx context.Context, a cliowner.Account, id, question string, m Mark) error {
	return c.do(ctx, a, http.MethodPost, turnPath(a, id, "/allow"), Authorization{Question: question, Mark: m}, nil)
}

func (c *Remote) EndTurn(ctx context.Context, a cliowner.Account, id string) (TurnEnd, error) {
	var out TurnEnd
	err := c.do(ctx, a, http.MethodPost, turnPath(a, id, "/end"), nil, &out)
	return out, err
}

func (c *Remote) KnownTurns(ctx context.Context) ([]KnownTurn, error) {
	var out struct {
		Turns []KnownTurn `json:"turns"`
	}
	err := c.do(ctx, cliowner.Account{}, http.MethodGet, knownTurnsPath, nil, &out)
	return out.Turns, err
}
