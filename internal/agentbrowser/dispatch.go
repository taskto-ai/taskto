package agentbrowser

import (
	"context"
	"errors"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/cliowner"
)

type Computers interface {
	BrowserNode(ctx context.Context, user, workspace int64) (browser.Computer, bool, error)
	BrowserRemote(ctx context.Context, user, workspace, node int64) (browser.Browsers, error)
}

func (s *Service) WithNodes(n interface {
	Locations
	Computers
}) *Service {
	s.locs, s.comps = n, n
	return s
}

var errOffline = apierr.New(http.StatusServiceUnavailable, apierr.CodeBrowserNodeOffline, "the computer the browser runs on isn't connected: check that it is on and online")

type notUsable struct{ error }

func (n notUsable) Unwrap() error { return n.error }

var onServer = browser.Location{Kind: browser.OnServer}

type route struct {
	b        browser.Browsers
	acct     cliowner.Account
	computer bool
	loc      browser.Location
}

func (s *Service) nodeErr(ctx context.Context, err error) error {
	var e *apierr.Error
	if errors.As(err, &e) {
		return err
	}
	return internalError(ctx, err)
}

func (s *Service) serverRoute(ctx context.Context, user int64) (route, error) {
	acct, err := s.acct(ctx, user)
	if err != nil {
		return route{}, err
	}
	return route{b: s.b, acct: acct, loc: onServer}, nil
}

func (s *Service) statusRoute(ctx context.Context, user int64, loc *browser.Location) (route, error) {
	if loc != nil && loc.Kind == browser.OnComputer {
		remote, err := s.comps.BrowserRemote(ctx, user, 0, loc.NodeID)
		return route{b: remote, acct: cliowner.Account{User: user}, computer: true}, err
	}
	return s.serverRoute(ctx, user)
}

func (s *Service) stillServer(ctx context.Context, user int64) error {
	_, chosen, err := s.comps.BrowserNode(ctx, user, 0)
	switch {
	case err != nil:
		return s.nodeErr(ctx, err)
	case chosen:
		return computerRefusal(browser.Location{Kind: browser.OnComputer})
	}
	return nil
}

func (s *Service) target(ctx context.Context, user, workspace int64) (route, error) {
	if s.comps == nil {
		if err := s.Usable(ctx, user); err != nil {
			return route{}, notUsable{err}
		}
		return route{b: s.b, loc: onServer}, nil
	}
	comp, chosen, nodeErr := s.comps.BrowserNode(ctx, user, workspace)
	why := s.usableHere(ctx, user)
	if chosen && errors.Is(why, cliaccounts.ErrNoBoundary) {
		why = nil
	}
	if why != nil {
		return route{}, notUsable{why}
	}
	if nodeErr != nil {
		return route{}, s.nodeErr(ctx, nodeErr)
	}
	if !chosen {
		return route{b: s.b, loc: onServer}, nil
	}
	if !comp.Online {
		return route{}, errOffline
	}
	remote, err := s.comps.BrowserRemote(ctx, user, workspace, comp.ID)
	if err != nil {
		return route{}, s.nodeErr(ctx, err)
	}
	loc := browser.Location{Kind: browser.OnComputer, NodeID: comp.ID, Name: comp.Name, Online: true}
	return route{b: remote, acct: cliowner.Account{User: user}, computer: true, loc: loc}, nil
}

func (s *Service) bound(ctx context.Context, user int64, rt route) (route, error) {
	if rt.computer {
		return rt, nil
	}
	rt, err := s.serverRoute(ctx, user)
	if err == nil && s.comps != nil {
		err = s.stillServer(ctx, user)
	}
	return rt, err
}

func (s *Service) released(ctx context.Context, user int64, rt route, err error) error {
	if err != nil || rt.computer || s.comps == nil {
		return err
	}
	return s.stillServer(ctx, user)
}

func (s *Service) refuse(w http.ResponseWriter, r *http.Request, err error) {
	var e *apierr.Error
	var nu notUsable
	switch {
	case errors.As(err, &e):
		apierr.WriteError(w, e)
	case errors.As(err, &nu):
		writeError(w, http.StatusConflict, unusable(err), err.Error())
	default:
		browserError(w, r, err)
	}
}

func reasonOf(err error) (apierr.Code, string) {
	var e *apierr.Error
	if errors.As(err, &e) {
		return e.Code, e.Msg
	}
	if errors.Is(err, browser.ErrNodeOffline) {
		return apierr.CodeBrowserNodeOffline, err.Error()
	}
	return apierr.CodeBrowserUnusable, "the agent browser can't be used now"
}

func (s *Service) computerWhy(loc browser.Location) error {
	switch {
	case loc.Gone || s.comps == nil:
		return computerRefusal(loc)
	case !loc.Online:
		return errOffline
	}
	return nil
}

func (s *Service) statusFrom(ctx context.Context, user int64, rt route, out Status) (Status, error) {
	err := s.released(ctx, user, rt, nil)
	var st map[browser.Kind]browser.State
	if err == nil {
		st, err = rt.b.Status(ctx, rt.acct)
	}
	if err == nil {
		err = s.released(ctx, user, rt, nil)
	}
	var e *apierr.Error
	switch {
	case err == nil:
	case ctx.Err() != nil || (errors.As(err, &e) && e.Status >= http.StatusInternalServerError && e.Code == apierr.CodeInternal):
		return out, err
	case rt.computer || errors.As(err, &e):
		out.ReasonCode, out.Reason = reasonOf(err)
		return out, nil
	default:
		return out, err
	}
	out.Enabled, out.Browsers = true, st
	if !st[browser.Personal].Available && !st[browser.Testing].Available {
		out.Enabled, out.ReasonCode, out.Reason = false, apierr.CodeBrowserNotInstalled, "the browser isn't installed on the CLI worker"
		if rt.computer {
			out.Reason = "the browser isn't available on the computer"
			if st[browser.Personal].Reason == "no_display" {
				out.ReasonCode = apierr.CodeBrowserNoDisplay
			}
		}
	}
	return out, nil
}
