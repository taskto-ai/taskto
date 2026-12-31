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

	errNodeOutdated = apierr.New(http.StatusConflict, apierr.CodeBrowserNodeOutdated,
		"The taskto program on the user's computer is too old for the agent browser: it can't say whether the browser "+
			"is signed in to this server. Don't retry: ask the user to update it.")

	errWorkerOutdated = apierr.New(http.StatusConflict, apierr.CodeBrowserWorkerOutdated,
		"The server's CLI worker is too old for the agent browser: it can't say whether the browser is signed in to "+
			"this server. Don't retry: ask the user to have the server's operator update the CLI worker.")
)

func (s *Service) endOwnLogins(ctx context.Context, user int64, rt route, act browser.Action) error {
	if s.logins == nil {
		return errNoLoginCheck
	}
	res, err := rt.b.Do(ctx, rt.acct, browser.Action{Op: browser.OpLogins, Browser: act.Browser, URL: act.URL})
	var unknown *browser.BadAction
	switch {
	case errors.As(err, &unknown) && rt.computer:
		return errNodeOutdated
	case errors.As(err, &unknown):
		return errWorkerOutdated
	case err != nil:
		return err
	case len(res.Logins) == 0:
		return nil
	}
	ended, err := s.logins.EndAgentBrowserLogins(ctx, user, res.Logins)
	if err == nil && ended > 0 {
		err = errOwnLogin
	}
	return err
}
