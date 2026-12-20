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

const countDeletedSQL = `SELECT count(*) FROM ` + recordstore.AppRecordsFrom + ` WHERE r.deleted_at IS NOT NULL AND ` + retention.DeletedBeforeSQL + ` AND NOT ` + recordstore.SpaceRecordHeld

const expiredIDsSQL = `
	SELECT r.id FROM ` + recordstore.AppRecordsFrom + `
	WHERE r.deleted_at IS NOT NULL AND ` + retention.DeletedBeforeSQL + `
	  AND NOT ` + recordstore.SpaceRecordHeld + `
	  AND NOT EXISTS (SELECT 1 FROM app_effects e WHERE e.record_id = r.id AND e.state IN ('pending', 'running'))
	LIMIT ?`

func CountDeletedBefore(ctx context.Context, q retention.Counter, cutoffs retention.Cutoffs) (int64, error) {
	var n int64
	if err := q.QueryRowContext(ctx, countDeletedSQL, cutoffs.QueryArgs()...).Scan(&n); err != nil {
		return 0, err
	}
	stored, err := recordstore.CountDeletedBefore(ctx, q, cutoffs)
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
		windows, err := retention.SpaceWindows(ctx, tx)
		if err != nil {
			return err
		}
		cutoffs := retention.Resolve(decision, windows, now)
		if cutoffs.None() {
			done = true
			return nil
		}
		rows, err := tx.QueryContext(ctx, expiredIDsSQL, cutoffs.QueryArgs(retentionBatch)...)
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
			stored, err := recordstore.PurgeDeleted(ctx, tx, cutoffs, retentionBatch-len(ids))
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
			if err := cutoffs.End(ctx, tx, now); err != nil {
				return err
			}
			if err := retention.EndReleases(ctx, tx, retention.KindSpaceHold, now); err != nil {
				return err
			}
		}
		if len(ids) == 0 {
			return nil
		}
		list, err := json.Marshal(ids)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE app_operations SET record_id = NULL WHERE record_id IN (SELECT value FROM json_each(?))`, string(list)); err != nil {
			return err
		}
		n, err := recordstore.PurgeAppRecords(ctx, tx, ids)
		removed += n
		return err
	})
	if err != nil {
		return 0, false, fmt.Errorf("purging deleted records: %w", err)
	}
	return removed, done, nil
}
