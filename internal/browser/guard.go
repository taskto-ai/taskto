package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	guardStepWait   = 20 * time.Second
	guardAnswerKeep = 8192
	guardGoneKeep   = 65536
	codeNoMethod    = -32601
	codeNoSession   = -32001
)

var (
	autoAttachParams = map[string]any{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true}
	fetchParams      = map[string]any{"handleAuthRequests": true, "patterns": []any{map[string]any{"urlPattern": "*", "requestStage": "Request"}}}
)

var (
	ErrGuardWarmUp = errors.New("the browser did not accept the filter's credentials")
	errGuardAttach = errors.New("devtools: an attach event nobody could read")
)

type guardStep struct {
	method string
	params any
}

type Guard struct {
	filter    *Filter
	origin    string
	secret    string
	stepWait  time.Duration
	c         atomic.Pointer[cdp]
	installed atomic.Pointer[chan struct{}]

	paused  atomic.Int64
	pending atomic.Int64
	answers atomic.Int64

	mu       sync.Mutex
	answered map[string]map[string]struct{}
	nAnswers int
	gone     map[string]struct{}
	sessions map[string]string
	err      error
	failOnce sync.Once
}

func NewGuard(f *Filter) *Guard {
	return &Guard{filter: f, origin: "http://" + f.Addr(), secret: f.secret, stepWait: guardStepWait, answered: map[string]map[string]struct{}{}, gone: map[string]struct{}{}, sessions: map[string]string{}}
}

func (g *Guard) Connect(w io.WriteCloser, r io.Reader) *cdp {
	c := newCDPEvents(w, r, g.handle)
	g.c.Store(c)
	go func() {
		<-c.Done()
		if err := c.closedErr(); errors.Is(err, errEventBacklog) {
			_ = g.fail(err)
		}
	}()
	return c
}

func (g *Guard) Pending() int64 { return g.pending.Load() }

func (g *Guard) Err() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.err
}

func (g *Guard) Install(ctx context.Context) error {
	installed := make(chan struct{})
	g.installed.Store(&installed)
	defer close(installed)
	c := g.c.Load()
	if err := c.Call(ctx, "", "Target.setAutoAttach", autoAttachParams, nil); err != nil {
		return g.fail(err)
	}
	if err := g.warmUp(ctx, c); err != nil {
		return g.fail(err)
	}
	return nil
}

func (g *Guard) warmUp(ctx context.Context, c *cdp) error {
	var created struct {
		TargetID string `json:"targetId"`
	}
	if err := c.Call(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank", "background": true}, &created); err != nil {
		return err
	}
	session, err := g.waitSession(ctx, created.TargetID)
	if err != nil {
		return fmt.Errorf("the warm-up tab was not guarded: %w", err)
	}
	var nav struct {
		ErrorText string `json:"errorText"`
	}
	if err := c.Call(ctx, session, "Page.navigate", map[string]any{"url": g.origin + "/"}, &nav); err != nil {
		return err
	}
	if nav.ErrorText != "" || g.answers.Load() == 0 {
		return fmt.Errorf("%w (%q, %d challenges answered)", ErrGuardWarmUp, nav.ErrorText, g.answers.Load())
	}
	return c.Call(ctx, "", "Target.closeTarget", map[string]any{"targetId": created.TargetID}, nil)
}

func (g *Guard) waitSession(ctx context.Context, target string) (string, error) {
	t := time.NewTicker(10 * time.Millisecond)
	defer t.Stop()
	for {
		g.mu.Lock()
		s, ok := g.sessions[target]
		err := g.err
		g.mu.Unlock()
		if err != nil {
			return "", err
		}
		if ok {
			return s, nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-t.C:
		}
	}
}

func (g *Guard) fail(err error) error {
	g.failOnce.Do(func() {
		if c := g.c.Load(); c != nil {
			if cause := c.overflow(); cause != nil {
				err = cause
			}
		}
		g.mu.Lock()
		g.err = err
		g.mu.Unlock()
		_ = g.filter.Close()
		if c := g.c.Load(); c != nil {
			_ = c.Close()
		}
	})
	return g.Err()
}

func (g *Guard) handle(ev cdpEvent) {
	switch ev.Method {
	case "Target.attachedToTarget":
		g.attached(ev)
	case "Fetch.authRequired":
		g.challenge(ev)
	case "Fetch.requestPaused":
		g.release(ev)
	case "Target.detachedFromTarget":
		g.detached(ev)
	}
}

func (g *Guard) detached(ev cdpEvent) {
	var p struct {
		SessionID string `json:"sessionId"`
	}
	if json.Unmarshal(ev.Params, &p) != nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.nAnswers -= len(g.answered[p.SessionID])
	delete(g.answered, p.SessionID)
	if len(g.gone) >= guardGoneKeep {
		g.gone = map[string]struct{}{}
	}
	g.gone[p.SessionID] = struct{}{}
	for target, session := range g.sessions {
		if session == p.SessionID {
			delete(g.sessions, target)
		}
	}
}

func isCode(err error, code int) bool {
	var ce *cdpError
	return errors.As(err, &ce) && ce.Code == code
}

func (g *Guard) stepContext() (context.Context, context.CancelFunc) {
	installed := g.installed.Load()
	if os.Getenv("GUARD_OLD") == "1" || installed == nil || isClosed(*installed) {
		return context.WithTimeout(context.Background(), g.stepWait)
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	go func() {
		select {
		case <-*installed:
		case <-ctx.Done():
			return
		}
		t := time.NewTimer(g.stepWait)
		defer t.Stop()
		select {
		case <-t.C:
			cancel(context.DeadlineExceeded)
		case <-ctx.Done():
		}
	}()
	return ctx, func() { cancel(nil) }
}

func (g *Guard) step(c *cdp, session, method string, params any, tolerateNoMethod bool) error {
	ctx, cancel := g.stepContext()
	defer cancel()
	begun := time.Now()
	err := c.Call(ctx, session, method, params, nil)
	fmt.Fprintf(os.Stderr, "GUARDSTEP %s %d %v\n", method, time.Since(begun).Milliseconds(), err)
	if errors.Is(err, context.Canceled) {
		err = context.Cause(ctx)
	}
	if err == nil || isCode(err, codeNoSession) || (tolerateNoMethod && isCode(err, codeNoMethod)) {
		return nil
	}
	return err
}

func (g *Guard) continued(err error, what string) bool {
	if err == nil {
		return true
	}
	if !errors.Is(err, errPipeClosed) {
		_ = g.fail(fmt.Errorf("the browser could not be guarded (%s): %w", what, err))
		return false
	}
	return true
}

func (g *Guard) attached(ev cdpEvent) {
	var p struct {
		SessionID          string `json:"sessionId"`
		WaitingForDebugger bool   `json:"waitingForDebugger"`
		TargetInfo         struct {
			TargetID string `json:"targetId"`
			Type     string `json:"type"`
		} `json:"targetInfo"`
	}
	c := g.c.Load()
	if err := json.Unmarshal(ev.Params, &p); err != nil || p.SessionID == "" {
		_ = g.fail(errGuardAttach)
		return
	}
	worker := strings.HasSuffix(p.TargetInfo.Type, "worker")
	steps := []guardStep{{"Fetch.enable", fetchParams}, {"Target.setAutoAttach", autoAttachParams}}
	if p.WaitingForDebugger {
		steps = append(steps, guardStep{"Runtime.runIfWaitingForDebugger", nil})
	}
	for _, s := range steps {
		if err := g.step(c, p.SessionID, s.method, s.params, worker && s.method == "Fetch.enable"); err != nil {
			_ = g.fail(fmt.Errorf("the browser could not be guarded (%s): %w", s.method, err))
			return
		}
	}
	g.mu.Lock()
	g.sessions[p.TargetInfo.TargetID] = p.SessionID
	g.mu.Unlock()
}

func (g *Guard) challenge(ev cdpEvent) {
	var p struct {
		RequestID     string `json:"requestId"`
		AuthChallenge struct {
			Source string `json:"source"`
			Origin string `json:"origin"`
			Scheme string `json:"scheme"`
		} `json:"authChallenge"`
	}
	if json.Unmarshal(ev.Params, &p) != nil {
		return
	}
	response := map[string]any{"response": "CancelAuth"}
	if p.AuthChallenge.Source == "Proxy" && p.AuthChallenge.Origin == g.origin && strings.EqualFold(p.AuthChallenge.Scheme, "basic") && g.firstAnswer(ev.Session, p.RequestID) {
		response = map[string]any{"response": "ProvideCredentials", "username": filterUser, "password": g.secret}
		g.answers.Add(1)
	}
	err := g.step(g.c.Load(), ev.Session, "Fetch.continueWithAuth", map[string]any{"requestId": p.RequestID, "authChallengeResponse": response}, false)
	g.continued(err, "Fetch.continueWithAuth")
}

func (g *Guard) firstAnswer(session, request string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, away := g.gone[session]; away {
		return false
	}
	if _, seen := g.answered[session][request]; seen || g.nAnswers >= guardAnswerKeep {
		return false
	}
	if g.answered[session] == nil {
		g.answered[session] = map[string]struct{}{}
	}
	g.answered[session][request] = struct{}{}
	g.nAnswers++
	return true
}

func (g *Guard) release(ev cdpEvent) {
	var p struct {
		RequestID string `json:"requestId"`
	}
	if json.Unmarshal(ev.Params, &p) != nil {
		return
	}
	g.paused.Add(1)
	g.pending.Add(1)
	err := g.step(g.c.Load(), ev.Session, "Fetch.continueRequest", map[string]any{"requestId": p.RequestID}, false)
	if g.continued(err, "Fetch.continueRequest") {
		g.pending.Add(-1)
	}
}
