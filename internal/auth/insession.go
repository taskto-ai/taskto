package auth

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
)

func (s *Service) InSession(w http.ResponseWriter, r *http.Request, act func(ctx context.Context, tx *sql.Tx, userID int64) error) (bool, error) {
	if _, bearer := BearerToken(r); bearer {
		apierr.Write(w, http.StatusForbidden, apierr.CodeTokenRefused, "session required")
		return false, nil
	}
	u, ok := UserFrom(r.Context())
	if !ok {
		apierr.Write(w, http.StatusUnauthorized, apierr.CodeNotLoggedIn, "log in first")
		return false, nil
	}
	token := s.sessionToken(r)
	var actErr error
	err := s.write(r.Context(), func(tx *sql.Tx) error {
		if _, err := s.callerSession(r.Context(), tx, u.ID, token); err != nil {
			return err
		}
		if err := act(r.Context(), tx, u.ID); err != nil {
			actErr = err
			return err
		}
		return nil
	})
	switch {
	case err == nil:
		return true, nil
	case actErr != nil:
		return false, actErr
	case errors.Is(err, errSessionGone):
		apierr.Write(w, http.StatusUnauthorized, apierr.CodeNotLoggedIn, "log in first")
	default:
		serverError(w, r, err)
	}
	return false, nil
}
