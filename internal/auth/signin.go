package auth

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"
)

const (
	loginPassword = "password"
	loginSSO      = "sso"
)

var errSignInStale = errors.New("sign in again with your provider, then try again")

type SignIn struct {
	Method  string
	Binding string
	At      time.Time
}

func (in SignIn) Provider() bool { return in.Method == loginSSO && in.Binding != "" }

func (s *Service) SignInBinding(p SSOProvider, subject, origin string) string {
	if s.key == nil {
		return ""
	}
	scopes := slices.Clone(p.Scopes)
	slices.Sort(scopes)
	scopes = slices.Compact(scopes)
	parts := []string{p.ID, p.Issuer, subject, p.ClientID, p.ClientSecret, origin,
		strconv.FormatBool(p.TrustEmail), strconv.FormatBool(p.Screen)}
	parts = append(parts, scopes...)
	return hex.EncodeToString(s.key.MAC("sso session binding v1", lengthPrefixed(parts...)))
}

func (s *Service) sessionSignIn(ctx context.Context, q querier, userID int64, token string, now time.Time) (SignIn, error) {
	if token == "" {
		return SignIn{}, errSessionGone
	}
	var in SignIn
	var created string
	err := q.QueryRowContext(ctx, `
		SELECT login_method, sso_binding, created_at FROM sessions WHERE token_hash = ? AND user_id = ? AND expires_at > ?`,
		hashToken(token), userID, stamp(now)).Scan(&in.Method, &in.Binding, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return SignIn{}, errSessionGone
	}
	if err != nil {
		return SignIn{}, err
	}
	if in.At, err = time.Parse(timeFormat, created); err != nil {
		return SignIn{}, err
	}
	return in, nil
}

func (s *Service) SessionSignIn(ctx context.Context, tx *sql.Tx, r *http.Request, userID int64) (SignIn, error) {
	return s.sessionSignIn(ctx, tx, userID, s.sessionToken(r), s.now())
}

func (s *Service) freshProviderSignIn(ctx context.Context, tx *sql.Tx, userID int64, token string) error {
	var hash string
	if err := tx.QueryRowContext(ctx, `SELECT password_hash FROM users WHERE id = ?`, userID).Scan(&hash); err != nil {
		return err
	}
	if hash != "" {
		return errPasswordChanged
	}
	now := s.now()
	in, err := s.sessionSignIn(ctx, tx, userID, token, now)
	if err != nil {
		return err
	}
	if !in.Provider() || in.At.After(now) || now.Sub(in.At) > freshLogin {
		return errSignInStale
	}
	return nil
}

func (s *Service) SignInSurvives(ctx context.Context, q SSOQuerier, userID int64, in SignIn, providers []SSOProvider, origin string) (bool, error) {
	if !in.Provider() || origin == "" {
		return false, nil
	}
	rs, err := q.QueryContext(ctx, `SELECT issuer, subject FROM user_identities WHERE user_id = ?`, userID)
	if err != nil {
		return false, err
	}
	defer func() { _ = rs.Close() }()
	linked := map[string][]string{}
	for rs.Next() {
		var issuer, subject string
		if err := rs.Scan(&issuer, &subject); err != nil {
			return false, err
		}
		linked[issuer] = append(linked[issuer], subject)
	}
	if err := rs.Err(); err != nil {
		return false, err
	}
	for _, p := range providers {
		for _, subject := range linked[p.Issuer] {
			if subtle.ConstantTimeCompare([]byte(s.SignInBinding(p, subject, origin)), []byte(in.Binding)) == 1 {
				return true, nil
			}
		}
	}
	return false, nil
}

func (s *Service) RunningIssuers() []string {
	var out []string
	for _, c := range s.sso.providers {
		out = append(out, c.cfg.Issuer)
	}
	return out
}
