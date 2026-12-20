package auth

import (
	"context"
	"database/sql"
	"time"

	"taskto.ai/taskto/internal/retention"
)

type tokenOverLimit struct{ days int64 }

func (e tokenOverLimit) Error() string {
	return "an access token may last at most the number of days the server allows"
}

func (s *Service) SetAccessTokenMaxAge(d time.Duration) { s.tokenMaxAge.Store(int64(max(d, 0))) }

func (s *Service) accessTokenMaxAge() time.Duration { return time.Duration(s.tokenMaxAge.Load()) }

func (s *Service) tokenMaxDays() *int64 {
	age := s.accessTokenMaxAge()
	if age == 0 {
		return nil
	}
	days := int64(age / (24 * time.Hour))
	return &days
}

func (s *Service) liveTokenArgs(now time.Time) []any {
	born := ""
	if age := s.accessTokenMaxAge(); age > 0 {
		born = stamp(now.Add(-age))
	}
	return []any{stamp(now), born}
}

func (s *Service) checkTokenExpiry(expires *string, now time.Time) error {
	age := s.accessTokenMaxAge()
	if age == 0 {
		return nil
	}
	if expires == nil || *expires > stamp(now.Add(age)) {
		return tokenOverLimit{days: int64(age / (24 * time.Hour))}
	}
	return nil
}

const tokensPastCap = `FROM access_tokens WHERE (expires_at IS NULL OR expires_at > ?) AND created_at <= ?`

func CountAccessTokensBefore(ctx context.Context, q retention.Counter, cutoff time.Time, now time.Time) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT count(*) `+tokensPastCap, stamp(now), stamp(cutoff)).Scan(&n)
	return n, err
}

func EndAccessTokensOutside(ctx context.Context, tx *sql.Tx, caps []time.Duration, now time.Time) error {
	shortest := time.Duration(0)
	for _, c := range caps {
		if c > 0 && (shortest == 0 || c < shortest) {
			shortest = c
		}
	}
	if shortest == 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx, `DELETE `+tokensPastCap, stamp(now), stamp(now.Add(-shortest)))
	return err
}

func (s *Service) AccessTokenMaxAge() time.Duration { return s.accessTokenMaxAge() }
