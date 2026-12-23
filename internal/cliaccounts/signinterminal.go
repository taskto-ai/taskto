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

func (s *Service) SignInOn(ctx context.Context, user, node int64, account string) (cliworker.CLI, int, error) {
	a, _, err := s.signInOn(ctx, user, node, account)
	return a.cli, a.number(), err
}

func (s *Service) signInOn(ctx context.Context, user, node int64, account string) (ref, bool, error) {
	a, ok := parseHandle(account)
	if !ok || !a.cli.OnComputer() || node == 0 {
		return ref{}, false, errSignInAccount
	}
	if s.mode == Off {
		return ref{}, false, apierr.New(http.StatusConflict, unusableCode(ErrOff), ErrOff.Error())
	}
	known, placed, err := s.load(ctx, user, a)
	if err != nil {
		return ref{}, false, err
	}
	if placed && known.node != node {
		return ref{}, false, errSignInElsewhere
	}
	return a, placed, nil
}

func (s *Service) CheckSignIn(ctx context.Context, user, node int64, account string) error {
	a, placed, err := s.signInOn(ctx, user, node, account)
	if err != nil {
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
