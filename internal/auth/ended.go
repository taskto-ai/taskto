package auth

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"
)

const (
	EndedRetention = 30 * 24 * time.Hour
	endedBatch     = 1000

	FoundSignInRetention = 180 * 24 * time.Hour
)

func SweepEnded(ctx context.Context, db *sql.DB, now time.Time) (int64, error) {
	cutoff := stamp(now.Add(-EndedRetention))
	var total int64
	for _, q := range []struct{ what, before, sql string }{
		{"invitations", cutoff, `DELETE FROM invites WHERE id IN
			(SELECT id FROM invites WHERE COALESCE(accepted_at, expires_at) < ? LIMIT ?)`},
		{"password reset links", cutoff, `DELETE FROM password_resets WHERE id IN
			(SELECT id FROM password_resets WHERE expires_at < ? LIMIT ?)`},
		{"desktop sign-in codes", stamp(now), `DELETE FROM desktop_sign_ins WHERE session_id IN
			(SELECT session_id FROM desktop_sign_ins WHERE expires_at <= ? LIMIT ?)`},
		{"found sign-ins", stamp(now.Add(-FoundSignInRetention)), `DELETE FROM found_sign_ins WHERE id IN
			(SELECT id FROM found_sign_ins WHERE ended_at < ? LIMIT ?)`},
	} {
		for {
			res, err := db.ExecContext(ctx, q.sql, q.before, endedBatch)
			if err != nil {
				return total, fmt.Errorf("remove ended %s: %w", q.what, err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return total, err
			}
			total += n
			if n < endedBatch {
				break
			}
		}
	}
	return total, nil
}

func RetainEnded(ctx context.Context, db *sql.DB, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		switch n, err := SweepEnded(ctx, db, time.Now()); {
		case err != nil && ctx.Err() == nil:
			slog.Warn("auth: removing ended invitations, reset links, desktop sign-in codes and found sign-ins", "err", err)
		case n > 0:
			slog.Info("auth: removed ended invitations, reset links, desktop sign-in codes and found sign-ins", "rows", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
