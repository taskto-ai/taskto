package cliaccounts

import (
	"context"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/cliworker"
)

var (
	errSignInAccount   = apierr.New(http.StatusBadRequest, apierr.CodeBadRequest, "the account is not one that signs in on a computer")
	errSignInElsewhere = apierr.New(http.StatusConflict, apierr.CodeCLIAccountElsewhere, "this account runs somewhere else: move it first")
)

type boundedLogins struct{ nodeLogins }

func (b boundedLogins) Status(ctx context.Context, user int64, cli cliworker.CLI, slot cliworker.Slot) (cliworker.AuthStatus, error) {
	return b.statusIn(ctx, user, cli, slot)
}

func (s *Service) SignInOn(ctx context.Context, user, node int64, account string) (cliworker.CLI, int, func(context.Context) error, error) {
	a, opened, _, err := s.signInOn(ctx, user, node, account)
	if err != nil {
		return "", 0, nil, err
	}
	return a.cli, a.number(), func(ctx context.Context) error {
		return s.checkSignIn(ctx, user, node, account, opened)
	}, nil
}

func (s *Service) signInOn(ctx context.Context, user, node int64, account string) (ref, pin, bool, error) {
	a, ok := parseHandle(account)
	if !ok || !a.cli.OnComputer() || node == 0 {
		return ref{}, pin{}, false, errSignInAccount
	}
	if s.mode == Off {
		return ref{}, pin{}, false, apierr.New(http.StatusConflict, unusableCode(ErrOff), ErrOff.Error())
	}
	known, placed, err := s.load(ctx, user, a)
	if err != nil {
		return ref{}, pin{}, false, err
	}
	if placed && known.node != node {
		return ref{}, pin{}, false, errSignInElsewhere
	}
	return a, known.pin(), placed, nil
}

func (s *Service) checkSignIn(ctx context.Context, user, node int64, account string, opened pin) error {
	a, now, placed, err := s.signInOn(ctx, user, node, account)
	if err != nil || opened != (pin{}) && opened != now {
		return err
	}
	t := s.targetFor(node)
	if placed {
		if t, err = s.loginTarget(ctx, user, a); err != nil {
			return err
		}
		if t.node != node {
			return errSignInElsewhere
		}
	}
	if logins, ok := t.api.(nodeLogins); ok {
		t.api = boundedLogins{logins}
	}
	if placed {
		return s.checkSaved(ctx, user, a, t)
	}
	_, err = s.checkFirst(ctx, user, a, t)
	return err
}
