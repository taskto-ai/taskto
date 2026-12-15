package apps

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"taskto.ai/taskto/internal/recordstore"
	"taskto.ai/taskto/internal/retention"
)

const (
	DefaultDeletedRetention = 90 * 24 * time.Hour

	MaxRevisions = 500

	retentionBatch  = 200
	retentionBudget = 5 * time.Minute
)

func (s *Service) WithDeletedRetention(d time.Duration) *Service {
	s.deletedRetention = d
	return s
}

func (s *Service) WithRetentionPolicy(p retention.Policy) *Service {
	s.retentionPolicy = p
	return s
}

func (s *Service) DeletedRetention() time.Duration { return s.deletedRetention }

func (s *Service) policy() retention.Policy {
	if s.retentionPolicy != nil {
		return s.retentionPolicy
	}
	return retention.Fixed(s.deletedRetention)
}

func CountDeletedBefore(ctx context.Context, q retention.Counter, cutoff time.Time) (int64, error) {
	var n int64
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM app_rows WHERE deleted_at IS NOT NULL AND deleted_at < ?`, retention.Stamp(cutoff)).Scan(&n); err != nil {
		return 0, err
	}
	stored, err := recordstore.CountDeletedBefore(ctx, q, retention.Stamp(cutoff))
	return n + stored, err
}

func (s *Service) PurgeDeleted(ctx context.Context) (int, error) {
	now := s.clock()
	policy := s.policy()
	ctx, cancel := context.WithTimeout(ctx, retentionBudget)
	defer cancel()
	total := 0
	for ctx.Err() == nil {
		n, done, err := s.purgeBatch(ctx, policy, now)
		total += n
		if err != nil || done {
			return total, err
		}
	}
	return total, nil
}

func (s *Service) purgeBatch(ctx context.Context, policy retention.Policy, now time.Time) (int, bool, error) {
	removed := 0
	done := false
	err := s.write(ctx, func(tx *sql.Tx) error {
		removed, done = 0, false
		decision, err := policy(ctx, tx)
		if err != nil {
			return err
		}
		if decision.Off() {
			done = true
			return nil
		}
		rows, err := tx.QueryContext(ctx, `
			SELECT r.id FROM app_rows r
			WHERE r.deleted_at IS NOT NULL AND r.deleted_at < ?
			  AND NOT EXISTS (SELECT 1 FROM app_effects e WHERE e.record_id = r.id AND e.state IN ('pending', 'running'))
			LIMIT ?`, s.stamp(decision.Cutoff(now)), retentionBatch)
		if err != nil {
			return err
		}
		var ids []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if len(ids) < retentionBatch {
			stored, err := recordstore.PurgeDeleted(ctx, tx, s.stamp(decision.Cutoff(now)), retentionBatch-len(ids))
			if err != nil {
				return err
			}
			removed = stored
		}
		if len(ids)+removed < retentionBatch {
			done = true
			if err := decision.End(ctx, tx, now); err != nil {
				return err
			}
		}
		if len(ids) == 0 {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE app_row_ids SET high = max(high, coalesce((SELECT max(id) FROM app_rows), 0))`); err != nil {
			return err
		}
		list, err := json.Marshal(ids)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE app_operations SET record_id = NULL WHERE record_id IN (SELECT value FROM json_each(?))`, string(list)); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM app_rows WHERE deleted_at IS NOT NULL AND id IN (SELECT value FROM json_each(?))`, string(list))
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		removed += int(n)
		return err
	})
	if err != nil {
		return 0, false, fmt.Errorf("purging deleted records: %w", err)
	}
	return removed, done, nil
}
