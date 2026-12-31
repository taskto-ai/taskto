package agentbrowser

import (
	"context"
	"errors"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/browser"
)

type Logins interface {
	EndAgentBrowserLogins(ctx context.Context, actor int64, hashes []string) (int, error)
}

const ownServerNote = "This browser can't open the taskto server you work for: its pages, settings and approval " +
	"questions are for the user, in their own browser. Don't try another address of it. Use your taskto tools " +
	"instead, or ask the user to do it."

var (
	errNoLoginCheck = errors.New("agent browser: this service can't end the browser's sign-ins")

	errOwnLogin = apierr.New(http.StatusConflict, apierr.CodeBrowserOwnLogin,
		"The browser was signed in to the taskto server you work for. That sign-in was ended and nothing else was done, "+
			"because only the user may act there, in their own browser. Don't ask them to sign in to taskto here. "+
			"For anything else, take a new snapshot and go on.")

	errOwnLoginAfter = apierr.New(http.StatusConflict, apierr.CodeBrowserOwnLogin,
		"This action left the browser signed in to the taskto server you work for. That sign-in was ended, because only "+
			"the user may act there, in their own browser. Don't sign in to taskto here again, and don't ask them to.")

	errNodeOutdated = apierr.New(http.StatusConflict, apierr.CodeBrowserNodeOutdated,
		"The taskto program on the user's computer is too old for the agent browser: it can't say whether the browser "+
			"is signed in to this server. Don't retry: ask the user to update it.")

	errWorkerOutdated = apierr.New(http.StatusConflict, apierr.CodeBrowserWorkerOutdated,
		"The server's CLI worker is too old for the agent browser: it can't say whether the browser is signed in to "+
			"this server. Don't retry: ask the user to have the server's operator update the CLI worker.")
)

func (s *Service) endLoginsBefore(ctx context.Context, user int64, rt route, act browser.Action) error {
	ended, err := s.endOwnLogins(ctx, user, rt, browser.Action{Op: browser.OpLogins, Browser: act.Browser, URL: act.URL})
	if err == nil && ended {
		err = errOwnLogin
	}
	return err
}

func (s *Service) endLoginsAfter(ctx context.Context, user int64, rt route, kind browser.Kind) error {
	ended, err := s.endOwnLogins(ctx, user, rt, browser.Action{Op: browser.OpLogins, Browser: kind, Running: true})
	switch {
	case errors.Is(err, browser.ErrNotRunning):
		return nil
	case err == nil && ended:
		return errOwnLoginAfter
	}
	return err
}

func (s *Service) endOwnLogins(ctx context.Context, user int64, rt route, look browser.Action) (bool, error) {
	if s.logins == nil {
		return false, errNoLoginCheck
	}
	res, err := rt.b.Do(ctx, rt.acct, look)
	var unknown *browser.BadAction
	switch {
	case errors.As(err, &unknown) && rt.computer:
		return false, errNodeOutdated
	case errors.As(err, &unknown):
		return false, errWorkerOutdated
	case err != nil || len(res.Logins) == 0:
		return false, err
	}
	ended, err := s.logins.EndAgentBrowserLogins(ctx, user, res.Logins)
	return ended > 0, err
}
