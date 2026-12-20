package usage

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"
)

const pruneBatch = 1000

func Sweep(ctx context.Context, db *sql.DB, now time.Time) (int64, error) {
	cutoff := now.UTC().AddDate(0, 0, -RetentionDays).Format("2006-01-02")
	var total int64
	for _, q := range []struct{ what, sql string }{
		{"daily agent usage", `DELETE FROM agent_usage_daily WHERE rowid IN
			(SELECT rowid FROM agent_usage_daily WHERE day < ? LIMIT ?)`},
		{"counted agent turns", `DELETE FROM agent_usage_turns WHERE (user_id, turn) IN
			(SELECT user_id, turn FROM agent_usage_turns WHERE day < ? LIMIT ?)`},
	} {
		for {
			res, err := db.ExecContext(ctx, q.sql, cutoff, pruneBatch)
			if err != nil {
				return total, fmt.Errorf("prune %s: %w", q.what, err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return total, err
			}
			total += n
			if n < pruneBatch {
				break
			}
		}
	}
	return total, nil
}

func Retain(ctx context.Context, db *sql.DB, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		switch n, err := Sweep(ctx, db, time.Now()); {
		case err != nil && ctx.Err() == nil:
			slog.Warn("usage: removing old counts", "err", err)
		case n > 0:
			slog.Info("usage: removed counts past their retention", "rows", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
