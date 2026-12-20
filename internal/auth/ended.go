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
)

func SweepEnded(ctx context.Context, db *sql.DB, now time.Time) (int64, error) {
	cutoff := stamp(now.Add(-EndedRetention))
	var total int64
	for _, q := range []struct{ what, sql string }{
		{"invitations", `DELETE FROM invites WHERE id IN
			(SELECT id FROM invites WHERE COALESCE(accepted_at, expires_at) < ? LIMIT ?)`},
		{"password reset links", `DELETE FROM password_resets WHERE id IN
			(SELECT id FROM password_resets WHERE expires_at < ? LIMIT ?)`},
	} {
		for {
			res, err := db.ExecContext(ctx, q.sql, cutoff, endedBatch)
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
			slog.Warn("auth: removing ended invitations and reset links", "err", err)
		case n > 0:
			slog.Info("auth: removed ended invitations and reset links", "rows", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
