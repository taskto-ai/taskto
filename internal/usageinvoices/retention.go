package usageinvoices

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

const sweepBatch = 1000

func (s *Service) Sweep(ctx context.Context) (int64, error) {
	cutoff := s.earliest().Format(monthFormat)
	var total int64
	for {
		res, err := s.db.ExecContext(ctx, `DELETE FROM usage_invoices WHERE (workspace_id, month, engine) IN
			(SELECT workspace_id, month, engine FROM usage_invoices WHERE month < ? LIMIT ?)`, cutoff, sweepBatch)
		if err != nil {
			return total, fmt.Errorf("prune usage invoices: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return total, err
		}
		total += n
		if n < sweepBatch {
			return total, nil
		}
	}
}

func (s *Service) Retain(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		switch n, err := s.Sweep(ctx); {
		case err != nil && ctx.Err() == nil:
			slog.Warn("usage invoices: removing old invoices", "err", err)
		case n > 0:
			slog.Info("usage invoices: removed invoices past the usage retention", "invoices", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
