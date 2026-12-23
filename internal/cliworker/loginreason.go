package cliworker

import "slices"

type LoginReason string

const (
	LoginNotStarted        LoginReason = "not_started"
	LoginLinkNotRecognised LoginReason = "link_not_recognised"
	LoginCLIRefused        LoginReason = "cli_refused"
	LoginTimedOut          LoginReason = "expired"
	LoginNotSignedIn       LoginReason = "not_signed_in"
	LoginStatusUnreadable  LoginReason = "status_unreadable"
)

var loginReasons = []LoginReason{
	LoginNotStarted, LoginLinkNotRecognised, LoginCLIRefused, LoginTimedOut, LoginNotSignedIn, LoginStatusUnreadable,
}

func (r LoginReason) Valid() bool { return slices.Contains(loginReasons, r) }

func (l *Login) fail(reason LoginReason, msg string) { l.end(LoginFailed, reason, msg) }

func (l *Login) finish(state LoginState, msg string) { l.end(state, "", msg) }

func (l *Login) expire() {
	reason := LoginTimedOut
	if l.Info().State == LoginStarting {
		reason = LoginLinkNotRecognised
	}
	l.end(LoginExpired, reason, "the sign-in wasn't finished in time: start again")
}

func (l *Login) end(state LoginState, reason LoginReason, msg string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.info.State.Final() {
		l.info.State, l.info.Reason, l.info.Message = state, reason, msg
	}
}
