package cliaccounts

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/websocket"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/cliworker"
)

type terminalShell interface {
	ID() string
	Done() <-chan struct{}
	Input([]byte) error
	Resize(cliworker.TerminalSize) error
	Read(context.Context, int64) (int64, []byte, error)
	Close()
}

type terminalHub struct {
	ctx     context.Context
	scheme  string
	dial    func(context.Context, cliworker.TerminalOwner, cliworker.TerminalSize) (terminalShell, error)
	every   time.Duration
	mu      sync.Mutex
	running map[string]*deskTerminal
}

type terminalPrincipal struct {
	owner     cliworker.TerminalOwner
	workspace int64
}

type deskTerminal struct {
	terminalShell
	principal terminalPrincipal
	ctx       context.Context
	end       context.CancelFunc
	detach    context.CancelFunc
	readers   sync.WaitGroup
}

type TerminalList struct {
	Enabled bool     `json:"enabled"`
	IDs     []string `json:"ids"`
}

type TerminalEvent struct {
	Type  string `json:"type"`
	ID    string `json:"id,omitempty"`
	Start int64  `json:"start,omitempty"`
	Data  []byte `json:"data,omitempty"`
}

type terminalInput struct {
	Op    string `json:"op"`
	ID    string `json:"id"`
	After int64  `json:"after"`
	Cols  uint16 `json:"cols"`
	Rows  uint16 `json:"rows"`
	Data  string `json:"data"`
}

func (s *Service) EnableTerminals(parent context.Context, insecure bool) {
	if s.mode != Container {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	scheme := "https://"
	if insecure {
		scheme = "http://"
	}
	s.terminals = &terminalHub{ctx: ctx, scheme: scheme, every: time.Second, running: map[string]*deskTerminal{}, dial: func(ctx context.Context, owner cliworker.TerminalOwner, size cliworker.TerminalSize) (terminalShell, error) {
		return cliworker.DialTerminal(ctx, owner, size)
	}}
	s.wg.Go(func() {
		defer cancel()
		select {
		case <-ctx.Done():
		case <-s.closing:
		}
	})
}

func (s *Service) terminalAccess(ctx context.Context, p terminalPrincipal) bool {
	if s.mode != Container || s.terminals == nil || s.terminals.ctx.Err() != nil || ctx.Err() != nil {
		return false
	}
	user := p.owner.Account.User
	_, member, err := auth.MemberRole(ctx, s.db, p.workspace, user)
	if err != nil || !member {
		return false
	}
	mode, err := s.modeOf(ctx, p.workspace, user)
	if err != nil || !mode.valid() || !mode.usesOwn() {
		return false
	}
	account, err := s.Account(ctx, user)
	return err == nil && account == p.owner.Account
}

func (s *Service) terminalRoutes(mux *http.ServeMux, a *auth.Service) {
	const path = "/api/workspaces/{workspace}/terminals"
	route := func(live bool) http.Handler {
		return a.RequireMember(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			if len(r.Header.Values("Authorization")) != 0 {
				apierr.Write(w, 403, apierr.CodeTokenRefused, "session required")
				return
			}
			login, err := a.SessionPublicID(r)
			if err != nil || login == "" {
				apierr.Write(w, 401, apierr.CodeNotLoggedIn, "session required")
				return
			}
			m, _ := auth.MembershipFrom(r.Context())
			p := terminalPrincipal{workspace: m.WorkspaceID}
			p.owner.Login = login
			h := s.terminals
			if h != nil {
				p.owner.Account, err = s.Account(r.Context(), caller(r))
				if err != nil {
					serverError(w, r, err)
					return
				}
			}
			allowed := s.terminalAccess(r.Context(), p)
			if !live {
				result := TerminalList{Enabled: allowed, IDs: []string{}}
				if allowed {
					h.mu.Lock()
					for id, t := range h.running {
						if t.principal == p && t.ctx.Err() == nil {
							result.IDs = append(result.IDs, id)
						}
					}
					h.mu.Unlock()
					slices.Sort(result.IDs)
				}
				writeJSON(w, 200, result)
				return
			}
			if !allowed {
				apierr.Write(w, 404, apierr.CodeNotFound, "terminal unavailable")
				return
			}
			site := r.Header.Get("Sec-Fetch-Site")
			if len(r.Header.Values("Origin")) != 1 || !strings.EqualFold(r.Header.Get("Origin"), h.scheme+r.Host) || (site != "" && site != "same-origin") {
				apierr.Write(w, 403, apierr.CodeCrossOrigin, "cross-origin request refused")
				return
			}
			if _, ok := w.(http.Hijacker); !ok || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
				apierr.Write(w, 400, apierr.CodeInvalidJSON, "websocket required")
				return
			}
			websocket.Handler(func(ws *websocket.Conn) { s.liveTerminal(a, r, p, ws) }).ServeHTTP(w, r)
		}))
	}
	mux.Handle("GET "+path, route(false))
	mux.Handle("GET "+path+"/live", route(true))
}

func (s *Service) openDeskTerminal(a *auth.Service, r *http.Request, p terminalPrincipal, size cliworker.TerminalSize) (*deskTerminal, error) {
	h := s.terminals
	watch, stop := a.WatchSession(r.WithContext(h.ctx), h.every)
	ctx, cancel := context.WithCancel(watch)
	if !s.terminalAccess(ctx, p) {
		cancel()
		stop()
		return nil, cliworker.ErrTerminalDisabled
	}
	shell, err := h.dial(ctx, p.owner, size)
	if err != nil {
		cancel()
		stop()
		return nil, err
	}
	if !s.terminalAccess(ctx, p) {
		cancel()
		stop()
		shell.Close()
		return nil, cliworker.ErrTerminalDisabled
	}
	t := &deskTerminal{terminalShell: shell, principal: p, ctx: ctx, end: cancel}
	h.mu.Lock()
	t.readers.Add(1)
	h.running[t.ID()] = t
	h.mu.Unlock()
	s.wg.Go(func() {
		defer stop()
		defer func() {
			h.mu.Lock()
			delete(h.running, t.ID())
			h.mu.Unlock()
			t.readers.Wait()
			cancel()
		}()
		ticker := time.NewTicker(h.every)
		defer ticker.Stop()
		for {
			select {
			case <-shell.Done():
				return
			case <-ctx.Done():
			case <-ticker.C:
				if s.terminalAccess(ctx, p) {
					continue
				}
			}
			cancel()
			shell.Close()
			return
		}
	})
	return t, nil
}

func (s *Service) liveTerminal(a *auth.Service, r *http.Request, p terminalPrincipal, ws *websocket.Conn) {
	s.mu.Lock()
	select {
	case <-s.closing:
		s.mu.Unlock()
		return
	default:
	}
	s.wg.Add(1)
	s.mu.Unlock()
	defer s.wg.Done()
	h := s.terminals
	ws.MaxPayloadBytes = 64 << 10
	ctx, detach := context.WithCancel(h.ctx)
	defer detach()
	interrupt := context.AfterFunc(ctx, func() { _ = ws.SetDeadline(time.Now()) })
	defer interrupt()
	if ws.SetDeadline(time.Now().Add(15*time.Second)) != nil {
		return
	}
	var first terminalInput
	if websocket.JSON.Receive(ws, &first) != nil || first.After < 0 || !s.terminalAccess(ctx, p) {
		return
	}
	size := cliworker.TerminalSize{Cols: first.Cols, Rows: first.Rows}
	var t *deskTerminal
	switch first.Op {
	case "open":
		if first.ID != "" || first.After != 0 {
			return
		}
		var err error
		t, err = s.openDeskTerminal(a, r, p, size)
		if err != nil {
			why := "unavailable"
			if errors.Is(err, cliworker.ErrTerminalLimit) {
				why = "limit"
			}
			_ = websocket.JSON.Send(ws, TerminalEvent{Type: why})
			return
		}
	case "attach":
		h.mu.Lock()
		t = h.running[first.ID]
		if t == nil || t.principal != p || t.ctx.Err() != nil {
			h.mu.Unlock()
			_ = websocket.JSON.Send(ws, TerminalEvent{Type: "gone"})
			return
		}
		t.readers.Add(1)
		h.mu.Unlock()
		if t.Resize(size) != nil {
			t.readers.Done()
			return
		}
	default:
		return
	}
	defer t.readers.Done()
	h.mu.Lock()
	if t.detach != nil {
		t.detach()
	}
	t.detach = detach
	h.mu.Unlock()
	revoke := context.AfterFunc(t.ctx, detach)
	defer revoke()
	if ws.SetReadDeadline(time.Time{}) != nil || ctx.Err() != nil || t.ctx.Err() != nil || websocket.JSON.Send(ws, TerminalEvent{Type: "ready", ID: t.ID()}) != nil {
		return
	}
	inputDone := make(chan struct{})
	defer func() {
		detach()
		<-inputDone
	}()
	go func() {
		defer close(inputDone)
		defer detach()
		for {
			var in terminalInput
			if websocket.JSON.Receive(ws, &in) != nil || ctx.Err() != nil || t.ctx.Err() != nil || !s.terminalAccess(ctx, p) {
				return
			}
			switch in.Op {
			case "input":
				if len(in.Data) == 0 || len(in.Data) > 32768 || t.Input([]byte(in.Data)) != nil {
					return
				}
			case "resize":
				if t.Resize(cliworker.TerminalSize{Rows: in.Rows, Cols: in.Cols}) != nil {
					return
				}
			case "close":
				t.end()
				return
			default:
				return
			}
		}
	}()
	for pos := first.After; ; {
		start, data, err := t.Read(ctx, pos)
		if ctx.Err() != nil || t.ctx.Err() != nil || ws.SetWriteDeadline(time.Now().Add(5*time.Second)) != nil {
			return
		}
		if err != nil {
			_ = websocket.JSON.Send(ws, TerminalEvent{Type: "ended"})
			return
		}
		if websocket.JSON.Send(ws, TerminalEvent{Type: "output", Start: start, Data: data}) != nil {
			return
		}
		pos = start + int64(len(data))
	}
}
