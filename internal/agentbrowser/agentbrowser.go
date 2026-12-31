package agentbrowser

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/websocket"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
)

var ErrOff = errors.New("the agent browser is off on this server (-browser)")

type Service struct {
	b       browser.Browsers
	usable  func(ctx context.Context, user int64) error
	account func(ctx context.Context, user int64) (cliowner.Account, error)
	locs    Locations
	rt      *routed
	comps   Computers
	logins  Logins
	turns   turns
	times   controlTimes
}

func (s *Service) Occupancy(ctx context.Context) (running, limit int, ok bool, err error) {
	if s == nil {
		return 0, 0, false, nil
	}
	switch b := s.b.(type) {
	case interface{ Occupancy() (int, int) }:
		running, limit = b.Occupancy()
		return running, limit, true, nil
	case interface {
		Occupancy(context.Context) (int, int, error)
	}:
		running, limit, err = b.Occupancy(ctx)
		return running, limit, true, err
	}
	return 0, 0, false, nil
}

func New(b browser.Browsers, usable func(ctx context.Context, user int64) error, account func(ctx context.Context, user int64) (cliowner.Account, error)) *Service {
	return &Service{b: b, usable: usable, account: account, times: defaultControlTimes}
}

func (s *Service) acct(ctx context.Context, user int64) (cliowner.Account, error) {
	if s.account == nil {
		return cliowner.Account{}, errors.New("agent browser: no account resolver")
	}
	return s.account(ctx, user)
}

func (s *Service) Usable(ctx context.Context, user int64) error {
	if err := s.usableHere(ctx, user); err != nil {
		return err
	}
	return s.onComputer(ctx, user)
}

func (s *Service) usableHere(ctx context.Context, user int64) error {
	if s == nil || s.b == nil {
		return ErrOff
	}
	if s.usable != nil {
		return s.usable(ctx, user)
	}
	return nil
}

func (s *Service) Routes(mux *http.ServeMux, a *auth.Service) {
	s.logins = a
	me := func(h http.HandlerFunc) http.Handler { return a.RequireUser(h) }
	const base = "/api/me/browser"
	mux.Handle("GET "+base, me(s.handleStatus))
	mux.Handle("POST "+base+"/start", me(s.handleStart))
	mux.Handle("POST "+base+"/stop", me(s.handleStop))
	mux.Handle("GET "+base+"/live", me(s.handleLive(a)))
	if s.locs != nil {
		mux.Handle("PUT "+base+"/location", auth.CSRF(me(s.handleLocation(a))))
	}
	if s.rt != nil && s.rt.settable {
		mux.Handle("PUT "+base+"/route", auth.CSRF(me(s.handleRoute(a))))
	}
}

func caller(r *http.Request) int64 {
	u, _ := auth.UserFrom(r.Context())
	return u.ID
}

type Status struct {
	Enabled    bool                           `json:"enabled"`
	Reason     string                         `json:"reason,omitempty"`
	ReasonCode apierr.Code                    `json:"reason_code,omitempty"`
	Browsers   map[browser.Kind]browser.State `json:"browsers"`
	Location   *browser.Location              `json:"location,omitempty"`
	Route      *browser.RouteStatus           `json:"route,omitempty"`
}

func unusable(err error) apierr.Code {
	var e *apierr.Error
	switch {
	case errors.As(err, &e):
		return e.Code
	case errors.Is(err, ErrOff):
		return apierr.CodeBrowserOff
	case errors.Is(err, cliaccounts.ErrOff):
		return apierr.CodeBrowserCLIWorkersOff
	case errors.Is(err, cliaccounts.ErrNoBoundary):
		return apierr.CodeBrowserSingleUser
	default:
		return apierr.CodeBrowserUnusable
	}
}

func (s *Service) status(ctx context.Context, user int64) (Status, error) {
	return s.statusOf(ctx, user, true, nil)
}

func (s *Service) statusOf(ctx context.Context, user int64, contact bool, started *route) (Status, error) {
	out := Status{Browsers: map[browser.Kind]browser.State{}}
	if started != nil {
		if s.locs != nil {
			out.Location = &started.loc
		}
		return s.statusFrom(ctx, user, *started, out)
	}
	if s.locs != nil {
		loc, err := s.locs.BrowserLocation(ctx, user)
		if err != nil {
			return out, internalError(ctx, err)
		}
		out.Location = &loc
	}
	onComputer := out.Location != nil && out.Location.Kind == browser.OnComputer
	why := s.usableHere(ctx, user)
	if onComputer && s.comps != nil && errors.Is(why, cliaccounts.ErrNoBoundary) {
		why = nil
	}
	var e *apierr.Error
	if errors.As(why, &e) && e.Status >= http.StatusInternalServerError {
		return out, why
	}
	if why == nil && onComputer {
		why = s.computerWhy(*out.Location)
	}
	if why != nil {
		out.Reason, out.ReasonCode = why.Error(), unusable(why)
		return out, nil
	}
	if onComputer && !contact {
		out.Enabled = true
		return out, nil
	}
	rt, err := s.statusRoute(ctx, user, out.Location)
	if err != nil && onComputer {
		out.ReasonCode, out.Reason = reasonOf(err)
		return out, nil
	}
	if err != nil {
		return out, err
	}
	return s.statusFrom(ctx, user, rt, out)
}

func (s *Service) handleStatus(w http.ResponseWriter, r *http.Request) {
	st, err := s.status(r.Context(), caller(r))
	if err == nil {
		err = s.withRoute(r.Context(), caller(r), &st)
	}
	s.writeStatus(w, r, st, err)
}

func (s *Service) writeStatus(w http.ResponseWriter, r *http.Request, st Status, err error) {
	var e *apierr.Error
	if errors.As(err, &e) {
		apierr.WriteError(w, e)
		return
	}
	if err != nil {
		browserError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Service) usableOr409(w http.ResponseWriter, r *http.Request) bool {
	err := s.Usable(r.Context(), caller(r))
	if err == nil {
		return true
	}
	var e *apierr.Error
	if errors.As(err, &e) {
		apierr.WriteError(w, e)
		return false
	}
	writeError(w, http.StatusConflict, unusable(err), err.Error())
	return false
}

type expectedPlace struct {
	Kind   browser.LocationKind `json:"kind"`
	NodeID int64                `json:"node_id"`
}

func (e *expectedPlace) matches(loc browser.Location) bool {
	if e == nil {
		return true
	}
	if e.Kind != loc.Kind {
		return false
	}
	return e.Kind != browser.OnComputer || e.NodeID == loc.NodeID
}

func readKind(w http.ResponseWriter, r *http.Request) (browser.Kind, *expectedPlace, bool) {
	var req struct {
		Browser browser.Kind   `json:"browser"`
		Where   *expectedPlace `json:"where"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid body")
		return "", nil, false
	}
	if req.Browser == "" {
		req.Browser = browser.Personal
	}
	if !req.Browser.Valid() {
		writeError(w, http.StatusBadRequest, apierr.CodeBadRequest, `browser must be "personal" or "testing"`)
		return "", nil, false
	}
	if req.Where != nil && req.Where.Kind != browser.OnServer && req.Where.Kind != browser.OnComputer {
		writeError(w, http.StatusBadRequest, apierr.CodeBadRequest, `where.kind must be "server" or "computer"`)
		return "", nil, false
	}
	return req.Browser, req.Where, true
}

var errPlaceMoved = apierr.New(http.StatusConflict, apierr.CodeBrowserLocationMoved, "the browser runs somewhere else now: look at the browser you chose")

func (s *Service) handleStart(w http.ResponseWriter, r *http.Request) {
	user := caller(r)
	rt, err := s.target(r.Context(), user, 0)
	if err != nil {
		s.refuse(w, r, err)
		return
	}
	kind, where, ok := readKind(w, r)
	if !ok {
		return
	}
	if !where.matches(rt.loc) {
		s.refuse(w, r, errPlaceMoved)
		return
	}
	if rt, err = s.bound(r.Context(), user, rt); err != nil {
		s.refuse(w, r, err)
		return
	}
	adm := &admission{}
	ctx := context.WithValue(r.Context(), admissionKey{}, adm)
	if err := rt.b.Start(ctx, rt.acct, kind); err != nil {
		s.refuse(w, r, err)
		return
	}
	slog.InfoContext(r.Context(), "browser started", "user", user, "browser", kind)
	st, err := s.statusOf(r.Context(), user, true, &rt)
	if err == nil {
		s.withAdmittedRoute(r.Context(), user, &st, adm)
	}
	if err != nil && rt.computer {
		slog.WarnContext(r.Context(), "agent browser: status after a start failed", "err", err)
		st.Enabled, st.Reason, st.ReasonCode, err = false, "the agent browser can't be used now", apierr.CodeBrowserUnusable, nil
	}
	s.writeStatus(w, r, st, err)
}

func (s *Service) handleStop(w http.ResponseWriter, r *http.Request) {
	rt, err := s.target(r.Context(), caller(r), 0)
	if err != nil {
		s.refuse(w, r, err)
		return
	}
	kind, where, ok := readKind(w, r)
	if !ok {
		return
	}
	if !where.matches(rt.loc) {
		s.refuse(w, r, errPlaceMoved)
		return
	}
	if rt, err = s.bound(r.Context(), caller(r), rt); err != nil {
		s.refuse(w, r, err)
		return
	}
	if err = s.released(r.Context(), caller(r), rt, rt.b.Stop(r.Context(), rt.acct, kind)); err != nil {
		s.refuse(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleLive(a *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.live(a, w, r)
	}
}

var liveRecheck = 5 * time.Second

func (s *Service) live(a *auth.Service, w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		writeError(w, http.StatusForbidden, apierr.CodeCrossOrigin, "cross-origin request refused")
		return
	}
	if !s.usableOr409(w, r) {
		return
	}
	user := caller(r)
	ctx, stop := a.WatchSession(r, liveRecheck)
	defer stop()
	if ctx.Err() != nil {
		writeError(w, http.StatusUnauthorized, apierr.CodeNotLoggedIn, "log in first")
		return
	}
	if !speaksLiveProtocol(r) {
		writeError(w, http.StatusBadRequest, apierr.CodeBadRequest, "this page is from an older version of the server: reload it")
		return
	}
	ctx, end := context.WithCancel(ctx)
	defer end()
	if err := s.onComputer(ctx, user); err != nil {
		locationError(w, r, err)
		return
	}
	watching := make(chan struct{})
	go func() {
		defer close(watching)
		s.endLiveOnComputer(ctx, end, user, liveRecheck)
	}()
	defer func() {
		end()
		<-watching
	}()
	acct, err := s.acct(ctx, user)
	if err != nil {
		browserError(w, r, err)
		return
	}
	if err := s.onComputer(ctx, user); err != nil {
		locationError(w, r, err)
		return
	}
	live, err := s.b.OpenLive(ctx, acct)
	if err != nil {
		browserError(w, r, err)
		return
	}
	defer live.Close()
	if err := s.onComputer(ctx, user); err != nil {
		locationError(w, r, err)
		return
	}
	srv := websocket.Server{
		Handshake: func(cfg *websocket.Config, _ *http.Request) error {
			cfg.Protocol = []string{liveProtocol}
			return nil
		},
		Handler: func(ws *websocket.Conn) {
			ws.PayloadType = websocket.BinaryFrame
			ws.MaxPayloadBytes = 4 << 20
			slog.InfoContext(r.Context(), "browser live view opened", "user", user)
			start := time.Now()
			go func() {
				<-ctx.Done()
				_ = live.Close()
				closeWS(ws)
			}()
			control := s.newLiveControl(ctx, acct, ws, live)
			browser.Bridge(live, control)
			closeWS(ws)
			control.finish()
			slog.InfoContext(r.Context(), "browser live view closed", "user", user, "after", time.Since(start).Round(time.Second))
		},
	}
	srv.ServeHTTP(w, r)
}

const liveProtocol = "taskto-live-2"

func speaksLiveProtocol(r *http.Request) bool {
	for _, header := range r.Header.Values("Sec-WebSocket-Protocol") {
		for p := range strings.SplitSeq(header, ",") {
			if strings.TrimSpace(p) == liveProtocol {
				return true
			}
		}
	}
	return false
}

func closeWS(ws *websocket.Conn) {
	_ = ws.SetWriteDeadline(time.Now().Add(time.Second))
	_ = ws.Close()
}

func sameOrigin(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" {
		return site == "same-origin"
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	defaultPort := map[string]string{"https": "443", "http": "80"}[u.Scheme]
	strip := func(host string) string {
		if h, port, err := net.SplitHostPort(host); err == nil && port == defaultPort {
			return h
		}
		return host
	}
	return strings.EqualFold(strip(u.Host), strip(r.Host))
}

func browserError(w http.ResponseWriter, r *http.Request, err error) {
	var bad *browser.BadAction
	if f, ok := routeFailure(err); ok {
		writeError(w, f.status, f.code, f.message)
		return
	}
	switch {
	case errors.As(err, &bad):
		writeError(w, http.StatusBadRequest, apierr.CodeBadRequest, err.Error())
	case errors.Is(err, browser.ErrNotRunning):
		writeError(w, http.StatusConflict, apierr.CodeBrowserNotRunning, "the browser isn't running: start it first")
	case errors.Is(err, browser.ErrTooManyLive):
		writeError(w, http.StatusTooManyRequests, apierr.CodeBrowserTooManyLive, err.Error())
	case errors.Is(err, browser.ErrUnavailable):
		writeError(w, http.StatusServiceUnavailable, apierr.CodeBrowserNotInstalled, err.Error())
	case errors.Is(err, browser.ErrBusy):
		writeError(w, http.StatusServiceUnavailable, apierr.CodeBrowserBusy, err.Error())
	case errors.Is(err, browser.ErrClosed):
		writeError(w, http.StatusServiceUnavailable, apierr.CodeBrowserShuttingDown, err.Error())
	case errors.Is(err, browser.ErrAccountClosing), errors.Is(err, cliworker.ErrForgotten):
		writeError(w, http.StatusConflict, apierr.CodeBrowserAccountClosing, err.Error())
	case errors.Is(err, browser.ErrNodeOffline):
		writeError(w, http.StatusServiceUnavailable, apierr.CodeBrowserNodeOffline, err.Error())
	case errors.Is(err, browser.ErrNodePaused):
		writeError(w, http.StatusConflict, apierr.CodeNodePaused, err.Error())
	case errors.Is(err, browser.ErrNodeUnsafe):
		writeError(w, http.StatusConflict, apierr.CodeNodeAccountUnsafe, err.Error())
	case errors.Is(err, browser.ErrNoDisplay):
		writeError(w, http.StatusConflict, apierr.CodeBrowserNoDisplay, err.Error())
	case errors.Is(err, browser.ErrNodeUnavailable):
		writeError(w, http.StatusServiceUnavailable, apierr.CodeBrowserNotInstalled, err.Error())
	case errors.Is(err, browser.ErrNodeFailed):
		writeError(w, http.StatusBadGateway, apierr.CodeBrowserUnusable, err.Error())
	case errors.Is(err, browser.ErrUnreachable):
		writeError(w, http.StatusServiceUnavailable, apierr.CodeCLIWorkerNotReady, cliaccounts.ErrNotReady.Error())
	default:
		serverError(w, r, err)
	}
}

func serverError(w http.ResponseWriter, r *http.Request, err error) {
	slog.ErrorContext(r.Context(), "agent browser: request failed", "path", r.URL.Path, "err", err)
	apierr.Internal(w)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code apierr.Code, msg string) {
	apierr.Write(w, status, code, msg)
}

var _ agenttools.BrowserTools = (*Service)(nil)
