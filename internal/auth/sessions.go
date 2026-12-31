package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
)

var (
	errSessionCurrent = errors.New("this is the session you are using: sign out instead")
	errSessionGone    = errors.New("the session making the request has ended")
)

type Session struct {
	ID         string `json:"id"`
	Browser    string `json:"browser"`
	OS         string `json:"os"`
	CreatedAt  string `json:"created_at"`
	LastSeenAt string `json:"last_seen_at"`
	ExpiresAt  string `json:"expires_at"`
	Current    bool   `json:"current"`
}

func (s *Service) sessionRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/me/sessions", refuseTokens(s.RequireUser(http.HandlerFunc(s.handleSessions)).ServeHTTP))
	mux.Handle("DELETE /api/me/sessions", refuseTokens(s.RequireUser(http.HandlerFunc(s.handleRevokeOtherSessions)).ServeHTTP))
	mux.Handle("DELETE /api/me/sessions/{session}", refuseTokens(s.RequireUser(http.HandlerFunc(s.handleRevokeSession)).ServeHTTP))
}

func (s *Service) handleSessions(w http.ResponseWriter, r *http.Request) {
	u, _ := UserFrom(r.Context())
	sessions, err := s.sessionsOf(r.Context(), u.ID, hashToken(s.sessionToken(r)))
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]Session{"sessions": sessions})
}

func (s *Service) handleRevokeSession(w http.ResponseWriter, r *http.Request) {
	u, _ := UserFrom(r.Context())
	id := r.PathValue("session")
	if !validSessionPublicID(id) {
		apierr.Write(w, http.StatusNotFound, apierr.CodeSessionNotFound, "session not found")
		return
	}
	err := s.revokeSession(r.Context(), u.ID, id, s.sessionToken(r))
	switch {
	case errors.Is(err, errSessionGone):
		apierr.Write(w, http.StatusUnauthorized, apierr.CodeNotLoggedIn, "log in first")
		return
	case errors.Is(err, errNotFound):
		apierr.Write(w, http.StatusNotFound, apierr.CodeSessionNotFound, "session not found")
		return
	case errors.Is(err, errSessionCurrent):
		apierr.Write(w, http.StatusBadRequest, apierr.CodeSessionCurrent, errSessionCurrent.Error())
		return
	case err != nil:
		serverError(w, r, err)
		return
	}
	slog.InfoContext(r.Context(), "a session was signed out", "user_id", u.ID, "session", id)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleRevokeOtherSessions(w http.ResponseWriter, r *http.Request) {
	u, _ := UserFrom(r.Context())
	n, err := s.revokeOtherSessions(r.Context(), u.ID, s.sessionToken(r))
	switch {
	case errors.Is(err, errSessionGone):
		apierr.Write(w, http.StatusUnauthorized, apierr.CodeNotLoggedIn, "log in first")
		return
	case err != nil:
		serverError(w, r, err)
		return
	}
	slog.InfoContext(r.Context(), "the other sessions were signed out", "user_id", u.ID, "sessions", n)
	writeJSON(w, http.StatusOK, map[string]int64{"revoked": n})
}

func (s *Service) sessionsOf(ctx context.Context, userID int64, currentHash string) ([]Session, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT public_id, browser, os, created_at, COALESCE(last_seen_at, created_at), expires_at,
			token_hash = ?
		FROM sessions s
		WHERE user_id = ? AND expires_at > ?`+sessionInPolicy+`
		ORDER BY token_hash = ? DESC, COALESCE(last_seen_at, created_at) DESC, id DESC`,
		append(append([]any{currentHash, userID, stamp(s.now())}, s.policyArgs(s.now())...), currentHash)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := []Session{}
	for rows.Next() {
		var x Session
		if err := rows.Scan(&x.ID, &x.Browser, &x.OS, &x.CreatedAt, &x.LastSeenAt, &x.ExpiresAt, &x.Current); err != nil {
			return nil, err
		}
		all = append(all, x)
	}
	return all, rows.Err()
}

func (s *Service) callerSession(ctx context.Context, tx *sql.Tx, userID int64, token string) (publicID string, err error) {
	if token == "" {
		return "", errSessionGone
	}
	err = tx.QueryRowContext(ctx, `SELECT public_id FROM sessions WHERE token_hash = ? AND user_id = ? AND expires_at > ?`,
		hashToken(token), userID, stamp(s.now())).Scan(&publicID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errSessionGone
	}
	return publicID, err
}

func (s *Service) revokeSession(ctx context.Context, userID int64, publicID, token string) error {
	var endedHash string
	err := s.write(ctx, func(tx *sql.Tx) error {
		current, err := s.callerSession(ctx, tx, userID, token)
		if err != nil {
			return err
		}
		if publicID == current {
			return errSessionCurrent
		}
		err = tx.QueryRowContext(ctx, `DELETE FROM sessions WHERE public_id = ? AND user_id = ? AND expires_at > ? RETURNING token_hash`,
			publicID, userID, stamp(s.now())).Scan(&endedHash)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Actor: userID, Action: audit.SessionRevoked,
			TargetType: audit.TargetUser, Target: userID})
	})
	if err == nil {
		s.endLiveHashes(userID, endedHash)
	}
	return err
}

func (s *Service) revokeOtherSessions(ctx context.Context, userID int64, token string) (int64, error) {
	var ended []string
	err := s.write(ctx, func(tx *sql.Tx) error {
		if _, err := s.callerSession(ctx, tx, userID, token); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `DELETE FROM sessions WHERE user_id = ? AND token_hash <> ? AND expires_at > ? RETURNING token_hash`,
			userID, hashToken(token), stamp(s.now()))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var h string
			if err := rows.Scan(&h); err != nil {
				return err
			}
			ended = append(ended, h)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if len(ended) == 0 {
			return nil
		}
		return audit.Record(ctx, tx, audit.Event{Actor: userID, Action: audit.OtherSessionsRevoked,
			TargetType: audit.TargetUser, Target: userID, Details: audit.Details{"logins_ended": len(ended)}})
	})
	if err != nil {
		return 0, err
	}
	s.endLiveHashes(userID, ended...)
	return int64(len(ended)), nil
}

func (s *Service) EndAgentBrowserLogins(ctx context.Context, actor int64, hashes []string) (int, error) {
	list, err := json.Marshal(hashes)
	if err != nil {
		return 0, err
	}
	const matching = ` FROM sessions WHERE token_hash IN (SELECT value FROM json_each(?))`
	var held bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1`+matching+`)`, string(list)).Scan(&held); err != nil || !held {
		return 0, err
	}
	type login struct {
		user int64
		hash string
	}
	var ended []login
	err = s.write(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `DELETE`+matching+` RETURNING user_id, token_hash`, string(list))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var l login
			if err := rows.Scan(&l.user, &l.hash); err != nil {
				return err
			}
			ended = append(ended, l)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, l := range ended {
			if err := audit.Record(ctx, tx, audit.Event{Actor: actor, Action: audit.AgentBrowserLoginEnded,
				TargetType: audit.TargetUser, Target: l.user}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	for _, l := range ended {
		s.endLiveHashes(l.user, l.hash)
	}
	return len(ended), nil
}
