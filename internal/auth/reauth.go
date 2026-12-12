package auth

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"taskto.ai/taskto/internal/apierr"
)

type codesRefused struct{ wait time.Duration }

func (codesRefused) Error() string { return "too many wrong codes" }

func (s *Service) Reauthenticate(w http.ResponseWriter, r *http.Request, password, code string, act func(ctx context.Context, tx *sql.Tx, userID int64) error) (bool, error) {
	return s.ReauthenticateWhen(w, r, password, code, func(context.Context, *sql.Tx, int64) (bool, error) { return true, nil }, act)
}

func (s *Service) ReauthenticateWhen(w http.ResponseWriter, r *http.Request, password, code string, needsCode func(ctx context.Context, tx *sql.Tx, userID int64) (bool, error), act func(ctx context.Context, tx *sql.Tx, userID int64) error) (bool, error) {
	return s.reauthenticate(w, r, password, code, needsCode, act, false)
}

func (s *Service) ReauthenticateOrSignIn(w http.ResponseWriter, r *http.Request, password, code string, act func(ctx context.Context, tx *sql.Tx, userID int64) error) (bool, error) {
	return s.reauthenticate(w, r, password, code, func(context.Context, *sql.Tx, int64) (bool, error) { return true, nil }, act, true)
}

func (s *Service) reauthenticate(w http.ResponseWriter, r *http.Request, password, code string, needsCode func(ctx context.Context, tx *sql.Tx, userID int64) (bool, error), act func(ctx context.Context, tx *sql.Tx, userID int64) error, orSignIn bool) (bool, error) {
	if _, bearer := BearerToken(r); bearer {
		apierr.Write(w, http.StatusForbidden, apierr.CodeTokenRefused, "session required")
		return false, nil
	}
	u, _ := UserFrom(r.Context())
	if !s.needKey(w, r) {
		return false, nil
	}
	_, hash, err := s.userByEmail(r.Context(), u.Email)
	if err != nil {
		serverError(w, r, err)
		return false, nil
	}
	token := s.sessionToken(r)
	var prove func(ctx context.Context, tx *sql.Tx) error
	switch {
	case hash != "":
		verified, ok := s.checkOwnPassword(w, r, u, password)
		if !ok {
			return false, nil
		}
		prove = func(ctx context.Context, tx *sql.Tx) error {
			if err := s.passwordUnchanged(ctx, tx, u.ID, verified); err != nil {
				return err
			}
			_, err := s.callerSession(ctx, tx, u.ID, token)
			return err
		}
	case orSignIn:
		prove = func(ctx context.Context, tx *sql.Tx) error { return s.freshProviderSignIn(ctx, tx, u.ID, token) }
	default:
		apierr.Write(w, http.StatusForbidden, apierr.CodeReauthUnavailable, "this account has no password to ask for again")
		return false, nil
	}
	limits := append([]limitKey{{s.codePerIP, s.clientIP(r)}}, s.accountLimits(s.clientIP(r), u.ID)...)
	reserved := false
	var actErr error
	err = s.write(r.Context(), func(tx *sql.Tx) error {
		ctx := r.Context()
		if err := prove(ctx, tx); err != nil {
			return err
		}
		needed, err := needsCode(ctx, tx, u.ID)
		if err != nil {
			actErr = err
			return err
		}
		on, err := s.twoFactorOn(ctx, tx, u.ID)
		if err != nil {
			return err
		}
		if on && needed {
			ok, wait := takeAll(limits)
			if !ok {
				return codesRefused{wait}
			}
			reserved = true
			if err := s.useCode(ctx, tx, u.ID, code, false); err != nil {
				return err
			}
		}
		if err := act(ctx, tx, u.ID); err != nil {
			actErr = err
			return err
		}
		return nil
	})
	if reserved && !errors.Is(err, errWrongCode) {
		giveAll(limits)
	}
	var refused codesRefused
	switch {
	case err == nil:
		return true, nil
	case actErr != nil:
		return false, actErr
	case errors.As(err, &refused):
		tooManyCodes(w, refused.wait)
	case errors.Is(err, errSessionGone):
		apierr.Write(w, http.StatusUnauthorized, apierr.CodeNotLoggedIn, "log in first")
	case errors.Is(err, errSignInStale):
		apierr.Write(w, http.StatusForbidden, apierr.CodeReauthSignInRequired, err.Error())
	default:
		failTwoFactor(w, r, err)
	}
	return false, nil
}
