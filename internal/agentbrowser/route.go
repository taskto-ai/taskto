package agentbrowser

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"sync"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliowner"
)

type Routes interface {
	BrowserRoute(ctx context.Context, user int64) (browser.RouteChoice, error)
	CheckBrowserRoute(ctx context.Context, user, node int64) error
	ChooseBrowserRoute(ctx context.Context, tx *sql.Tx, user, node int64) error
	ClearBrowserRoute(ctx context.Context, user int64) error
	ClearBrowserRouteIn(ctx context.Context, tx *sql.Tx, user int64) error
	RestoreBrowserRoute(ctx context.Context, user, node int64) error
	BrowserRouteGrant(ctx context.Context, user, node int64, uid uint32, renew bool) (browser.RouteGrant, error)
	RevokeHome(user int64)
	HomeReady() bool
	CanRoute(user, node int64) error
}

type issued struct {
	node   int64
	uid    uint32
	secret []byte
	fp     [sha256.Size]byte
}

type person struct {
	rw    sync.RWMutex
	issue sync.Mutex
	held  *issued
}

type routed struct {
	browser.Browsers
	routes   Routes
	settable bool
	mu       sync.Mutex
	people   map[int64]*person
}

func (s *Service) WithRoutes(rt Routes) *Service {
	if rt == nil {
		return s
	}
	return s.withRoutes(rt, true)
}

func (s *Service) WithSavedRoutesGuard(sqlDB *sql.DB) *Service {
	if s.rt != nil {
		return s
	}
	return s.withRoutes(savedRoutes{db: sqlDB}, false)
}

func (s *Service) withRoutes(rt Routes, settable bool) *Service {
	if s.b == nil {
		return s
	}
	inner := s.b
	if s.rt != nil {
		inner = s.rt.Browsers
	}
	s.rt = &routed{Browsers: inner, routes: rt, settable: settable, people: map[int64]*person{}}
	s.b = s.rt
	return s
}

var errNoRouteBackend = errors.New("agent browser: this server has no route to paired computers")

type savedRoutes struct{ db *sql.DB }

func (g savedRoutes) BrowserRoute(ctx context.Context, user int64) (browser.RouteChoice, error) {
	var node int64
	err := g.db.QueryRowContext(ctx, `SELECT node_id FROM browser_routes WHERE user_id=?`, user).Scan(&node)
	if errors.Is(err, sql.ErrNoRows) {
		return browser.RouteChoice{}, nil
	}
	if err != nil {
		return browser.RouteChoice{}, err
	}
	return browser.RouteChoice{}, browser.ErrRouteUnavailable
}

func (savedRoutes) CheckBrowserRoute(context.Context, int64, int64) error { return errNoRouteBackend }

func (savedRoutes) ChooseBrowserRoute(context.Context, *sql.Tx, int64, int64) error {
	return errNoRouteBackend
}

func (savedRoutes) ClearBrowserRoute(context.Context, int64) error { return errNoRouteBackend }

func (savedRoutes) ClearBrowserRouteIn(context.Context, *sql.Tx, int64) error {
	return errNoRouteBackend
}

func (savedRoutes) RestoreBrowserRoute(context.Context, int64, int64) error {
	return errNoRouteBackend
}

func (savedRoutes) BrowserRouteGrant(context.Context, int64, int64, uint32, bool) (browser.RouteGrant, error) {
	return browser.RouteGrant{}, errNoRouteBackend
}

func (savedRoutes) RevokeHome(int64) {}

func (savedRoutes) HomeReady() bool { return false }

func (savedRoutes) CanRoute(int64, int64) error { return errNoRouteBackend }

func (r *routed) person(user int64) *person {
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.people[user]
	if p == nil {
		p = &person{}
		r.people[user] = p
	}
	return p
}

func (p *person) drop() {
	p.issue.Lock()
	defer p.issue.Unlock()
	p.held = nil
}

func (r *routed) revoke(p *person, user int64) {
	p.drop()
	r.routes.RevokeHome(user)
}

func (r *routed) secret(ctx context.Context, p *person, a cliowner.Account, node int64) ([]byte, error) {
	raw, err := r.RouteUID(ctx, a)
	if err != nil {
		return nil, err
	}
	if raw <= 0 || raw > math.MaxUint32 {
		return nil, browser.ErrRouteUnavailable
	}
	uid := uint32(raw)
	p.issue.Lock()
	defer p.issue.Unlock()
	g, err := r.routes.BrowserRouteGrant(ctx, a.User, node, uid, false)
	if err != nil {
		return nil, err
	}
	if g.Secret == nil {
		h := p.held
		if h != nil && h.node == node && h.uid == uid && subtle.ConstantTimeCompare(h.fp[:], g.Fingerprint[:]) == 1 {
			return append([]byte(nil), h.secret...), nil
		}
		if g, err = r.routes.BrowserRouteGrant(ctx, a.User, node, uid, true); err != nil {
			return nil, err
		}
		if g.Secret == nil {
			return nil, browser.ErrRouteUnavailable
		}
	}
	p.held = &issued{node: node, uid: uid, secret: append([]byte(nil), g.Secret...), fp: g.Fingerprint}
	return append([]byte(nil), g.Secret...), nil
}

func (r *routed) admit(ctx context.Context, p *person, a cliowner.Account, mayStart bool) ([]browser.StartOption, error) {
	choice, err := r.routes.BrowserRoute(ctx, a.User)
	if err != nil {
		return nil, err
	}
	if adm, ok := ctx.Value(admissionKey{}).(*admission); ok {
		adm.remember(choice)
	}
	if !choice.Chosen {
		return nil, nil
	}
	if !choice.Live {
		return nil, browser.ErrRouteNodeGone
	}
	if mayStart && !r.routes.HomeReady() {
		return nil, browser.ErrRouteUnavailable
	}
	if mayStart && !choice.Online {
		return nil, browser.ErrRouteNodeOffline
	}
	if mayStart && !choice.HomeConnection {
		return nil, browser.ErrRouteUnavailable
	}
	secret, err := r.secret(ctx, p, a, choice.NodeID)
	if err != nil {
		return nil, err
	}
	return []browser.StartOption{browser.WithRoute(secret)}, nil
}

func (r *routed) with(ctx context.Context, a cliowner.Account, mayStart bool, call func(opts []browser.StartOption) error) error {
	p := r.person(a.User)
	p.rw.RLock()
	defer p.rw.RUnlock()
	attempt := func() error {
		opts, err := r.admit(ctx, p, a, mayStart)
		if err != nil {
			return err
		}
		return call(opts)
	}
	err := attempt()
	if !errors.Is(err, browser.ErrRouteChanged) {
		return err
	}
	if err = r.Browsers.Stop(ctx, a, browser.Personal); err != nil {
		return err
	}
	return attempt()
}

func (r *routed) Start(ctx context.Context, a cliowner.Account, kind browser.Kind, opts ...browser.StartOption) error {
	if kind != browser.Personal {
		return r.Browsers.Start(ctx, a, kind, opts...)
	}
	return r.with(ctx, a, true, func(o []browser.StartOption) error {
		return r.Browsers.Start(ctx, a, kind, append(opts, o...)...)
	})
}

func (r *routed) Do(ctx context.Context, a cliowner.Account, act browser.Action, opts ...browser.StartOption) (browser.Result, error) {
	if act.Browser != browser.Personal {
		return r.Browsers.Do(ctx, a, act, opts...)
	}
	var res browser.Result
	err := r.with(ctx, a, act.Op != browser.OpTabs, func(o []browser.StartOption) (err error) {
		res, err = r.Browsers.Do(ctx, a, act, append(opts, o...)...)
		return err
	})
	return res, err
}

func (r *routed) OpenLive(ctx context.Context, a cliowner.Account, opts ...browser.StartOption) (io.ReadWriteCloser, error) {
	var live io.ReadWriteCloser
	err := r.with(ctx, a, false, func(o []browser.StartOption) (err error) {
		live, err = r.Browsers.OpenLive(ctx, a, append(opts, o...)...)
		return err
	})
	return live, err
}

func (r *routed) Stop(ctx context.Context, a cliowner.Account, kind browser.Kind) error {
	if kind != browser.Personal {
		return r.Browsers.Stop(ctx, a, kind)
	}
	p := r.person(a.User)
	p.rw.Lock()
	defer p.rw.Unlock()
	err := r.Browsers.Stop(ctx, a, kind)
	r.revoke(p, a.User)
	return err
}

func (r *routed) enable(ctx context.Context, a cliowner.Account, node int64, reauth func(act func(ctx context.Context, tx *sql.Tx, user int64) error) (bool, error)) (bool, error) {
	p := r.person(a.User)
	p.rw.Lock()
	defer p.rw.Unlock()
	if err := r.routes.CheckBrowserRoute(ctx, a.User, node); err != nil {
		return false, err
	}
	choice, err := r.routes.BrowserRoute(ctx, a.User)
	if err != nil {
		return false, err
	}
	if choice.Chosen && choice.Live && choice.NodeID == node {
		return true, nil
	}
	if err := r.routes.CanRoute(a.User, node); err != nil {
		return false, err
	}
	if _, err := r.RouteUID(ctx, a); err != nil {
		return false, err
	}
	done, err := reauth(func(ctx context.Context, tx *sql.Tx, user int64) error {
		if err := r.routes.CanRoute(user, node); err != nil {
			return err
		}
		return r.routes.ChooseBrowserRoute(ctx, tx, user, node)
	})
	if err != nil || !done {
		return false, err
	}
	r.revoke(p, a.User)
	if err := r.Browsers.Stop(ctx, a, browser.Personal); err != nil {
		if cerr := r.undo(context.WithoutCancel(ctx), a.User, choice); cerr != nil {
			slog.ErrorContext(ctx, "agent browser: undoing the route after its browser would not stop failed", "user", a.User)
			return choice.Chosen, nil
		}
		return false, browser.ErrRouteUnavailable
	}
	return true, nil
}

func (r *routed) undo(ctx context.Context, user int64, before browser.RouteChoice) error {
	if before.Chosen {
		return r.routes.RestoreBrowserRoute(ctx, user, before.NodeID)
	}
	return r.routes.ClearBrowserRoute(ctx, user)
}

func (r *routed) disable(ctx context.Context, a cliowner.Account, inSession func(act func(ctx context.Context, tx *sql.Tx, user int64) error) (bool, error)) (bool, error) {
	p := r.person(a.User)
	p.rw.Lock()
	defer p.rw.Unlock()
	choice, err := r.routes.BrowserRoute(ctx, a.User)
	if err != nil || !choice.Chosen {
		return err == nil, err
	}
	done, err := inSession(func(ctx context.Context, tx *sql.Tx, user int64) error {
		return r.routes.ClearBrowserRouteIn(ctx, tx, user)
	})
	if err != nil || !done {
		return false, err
	}
	r.revoke(p, a.User)
	if err := r.Browsers.Stop(ctx, a, browser.Personal); err != nil {
		slog.WarnContext(ctx, "agent browser: the browser did not stop after its route was turned off", "user", a.User)
	}
	return true, nil
}

type admissionKey struct{}

type admission struct {
	mu     sync.Mutex
	choice browser.RouteChoice
	seen   bool
}

func (a *admission) remember(c browser.RouteChoice) {
	a.mu.Lock()
	a.choice, a.seen = c, true
	a.mu.Unlock()
}

func (a *admission) last() (browser.RouteChoice, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.choice, a.seen
}

func (r *routed) status(ctx context.Context, user int64) (browser.RouteStatus, error) {
	choice, err := r.routes.BrowserRoute(ctx, user)
	if err != nil {
		return browser.RouteStatus{}, err
	}
	return r.statusOf(ctx, choice), nil
}

func (r *routed) statusOf(ctx context.Context, choice browser.RouteChoice) browser.RouteStatus {
	st := browser.RouteStatus{State: browser.RouteDirect, Available: browser.RouteSupported(ctx, r.Browsers) && r.routes.HomeReady()}
	if !choice.Chosen {
		return st
	}
	if choice.Live && choice.Online && !choice.HomeConnection {
		st.Available = false
	}
	st.NodeID, st.Name, st.State = choice.NodeID, choice.Name, browser.RouteRouted
	switch {
	case !choice.Live:
		st.State = browser.RouteGone
	case !choice.Online:
		st.State = browser.RouteOffline
	}
	return st
}

func (s *Service) withAdmittedRoute(ctx context.Context, user int64, st *Status, adm *admission) {
	err := s.withRoute(ctx, user, st)
	if err == nil {
		return
	}
	slog.WarnContext(ctx, "agent browser: the route's status after a start failed", "err", err)
	if choice, ok := adm.last(); ok && s.rt != nil && s.rt.settable {
		rs := s.rt.statusOf(ctx, choice)
		st.Route = &rs
	}
}

func (s *Service) withRoute(ctx context.Context, user int64, st *Status) error {
	if s.rt == nil || !s.rt.settable {
		return nil
	}
	rs, err := s.rt.status(ctx, user)
	if err != nil {
		return err
	}
	st.Route = &rs
	return nil
}

func (s *Service) handleRoute(a *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, ok := readLocation(w, r)
		if !ok {
			return
		}
		ctx, user := r.Context(), caller(r)
		if req.node != nil {
			if err := s.usableHere(ctx, user); err != nil {
				writeError(w, http.StatusConflict, unusable(err), err.Error())
				return
			}
		}
		acct, err := s.acct(ctx, user)
		if err != nil {
			routeError(w, r, err)
			return
		}
		if req.node == nil {
			done, err := s.rt.disable(ctx, acct, func(act func(ctx context.Context, tx *sql.Tx, user int64) error) (bool, error) {
				return a.InSession(w, r, act)
			})
			if err != nil {
				routeError(w, r, err)
				return
			}
			if done {
				s.writeRouteChanged(w, r)
			}
			return
		}
		done, err := s.rt.enable(ctx, acct, *req.node, func(act func(ctx context.Context, tx *sql.Tx, user int64) error) (bool, error) {
			return a.Reauthenticate(w, r, req.password, req.code, act)
		})
		if err != nil {
			routeError(w, r, err)
			return
		}
		if done {
			s.writeRouteChanged(w, r)
		}
	}
}

type routeFailureKind struct {
	err     error
	status  int
	code    apierr.Code
	message string
}

var routeFailures = []routeFailureKind{
	{browser.ErrRouteUnavailable, http.StatusServiceUnavailable, apierr.CodeBrowserRouteUnavailable, "the browser can't be sent through your computer"},
	{browser.ErrRouteNodeGone, http.StatusConflict, apierr.CodeBrowserRouteNodeGone, "the computer the browser browses through is no longer available: choose this server or another computer"},
	{browser.ErrRouteNodeOffline, http.StatusServiceUnavailable, apierr.CodeBrowserRouteNodeOffline, "the computer the browser browses through isn't connected"},
	{browser.ErrRouteChanged, http.StatusServiceUnavailable, apierr.CodeBrowserBusy, "the browser's route changed: try again"},
}

func routeFailure(err error) (routeFailureKind, bool) {
	for _, f := range routeFailures {
		if errors.Is(err, f.err) {
			return f, true
		}
	}
	return routeFailureKind{}, false
}

func routeError(w http.ResponseWriter, r *http.Request, err error) {
	var e *apierr.Error
	if errors.As(err, &e) {
		apierr.WriteError(w, e)
		return
	}
	browserError(w, r, err)
}

func (s *Service) writeRouteChanged(w http.ResponseWriter, r *http.Request) {
	st, err := s.status(r.Context(), caller(r))
	if rerr := s.withRoute(r.Context(), caller(r), &st); err == nil {
		err = rerr
	}
	if err != nil {
		slog.WarnContext(r.Context(), "agent browser: status after a route change failed", "err", err)
		st.Enabled, st.Reason, st.ReasonCode = false, "the agent browser can't be used now", apierr.CodeBrowserUnusable
	}
	writeJSON(w, http.StatusOK, st)
}
