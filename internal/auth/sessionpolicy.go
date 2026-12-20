package auth

import (
	"context"
	"database/sql"
	"time"

	"taskto.ai/taskto/internal/retention"
)

type SessionPolicy struct {
	Lifetime time.Duration
	Idle     time.Duration
}

func (s *Service) SetSessionPolicy(p SessionPolicy) {
	if p.Lifetime > 0 {
		s.lifetime.Store(int64(p.Lifetime))
	}
	s.idle.Store(int64(max(p.Idle, 0)))
}

func (s *Service) sessionLifetime() time.Duration { return time.Duration(s.lifetime.Load()) }

func (s *Service) sessionIdle() time.Duration { return time.Duration(s.idle.Load()) }

const sessionInPolicy = ` AND s.created_at > ? AND COALESCE(s.last_seen_at, s.created_at) > ?`

func (s *Service) policyArgs(now time.Time) []any {
	born := stamp(now.Add(-s.sessionLifetime()))
	active := ""
	if idle := s.sessionIdle(); idle > 0 {
		active = stamp(now.Add(-idle))
	}
	return []any{born, active}
}

func CountSessionsBefore(ctx context.Context, q retention.Counter, cutoff time.Time, now time.Time) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM sessions WHERE expires_at > ? AND created_at <= ?`,
		stamp(now), stamp(cutoff)).Scan(&n)
	return n, err
}

func CountSessionsIdleSince(ctx context.Context, q retention.Counter, cutoff time.Time, now time.Time) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM sessions WHERE expires_at > ? AND COALESCE(last_seen_at, created_at) <= ?`,
		stamp(now), stamp(cutoff)).Scan(&n)
	return n, err
}

func EndSessionsOutside(ctx context.Context, tx *sql.Tx, p SessionPolicy, now time.Time) error {
	if p.Lifetime > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE created_at <= ?`, stamp(now.Add(-p.Lifetime))); err != nil {
			return err
		}
	}
	if p.Idle > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE COALESCE(last_seen_at, created_at) <= ?`, stamp(now.Add(-p.Idle))); err != nil {
			return err
		}
	}
	return nil
}
