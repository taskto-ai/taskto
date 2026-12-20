package nodes

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

const (
	RemovedRetention = 30 * 24 * time.Hour
	removedBatch     = 100
)

const removedNodes = `DELETE FROM nodes WHERE id IN (
	SELECT n.id FROM nodes n
	WHERE n.removed_at IS NOT NULL AND n.removed_at < ?
	  AND NOT EXISTS (SELECT 1 FROM node_turns t WHERE t.node_id = n.id AND t.ended_at IS NULL)
	  AND NOT EXISTS (SELECT 1 FROM node_waits w WHERE w.node_id = n.id AND w.state IN ('open', 'sending'))
	  AND NOT EXISTS (SELECT 1 FROM node_jobs j WHERE j.node_id = n.id AND (j.state IN ('starting', 'running') OR j.wait IN ('open', 'sending')))
	  AND NOT EXISTS (SELECT 1 FROM browser_locations l WHERE l.node_id = n.id)
	  AND NOT EXISTS (SELECT 1 FROM browser_routes r WHERE r.node_id = n.id)
	ORDER BY n.id LIMIT ?)`

func (s *Service) SweepRemoved(ctx context.Context) (int64, error) {
	cutoff := s.now().Add(-RemovedRetention).UnixMilli()
	var total int64
	for {
		res, err := s.db.ExecContext(ctx, removedNodes, cutoff, removedBatch)
		if err != nil {
			return total, fmt.Errorf("remove computers removed past their window: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return total, err
		}
		total += n
		if n < removedBatch {
			return total, nil
		}
	}
}

func (s *Service) RetainRemoved(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		switch n, err := s.SweepRemoved(ctx); {
		case err != nil && ctx.Err() == nil:
			slog.Warn("nodes: removing computers removed past their window", "err", err)
		case n > 0:
			slog.Info("nodes: removed computers removed past their window", "rows", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
