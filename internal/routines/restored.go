package routines

import (
	"context"
	"database/sql"

	"taskto.ai/taskto/internal/apierr"
)

func EndRestored(ctx context.Context, tx *sql.Tx) error { return New(nil).endRestored(ctx, tx) }

func (s *Service) endRestored(ctx context.Context, tx *sql.Tx) error {
	if known, err := runsHave(ctx, tx, "acceptance"); err != nil || !known {
		return err
	}
	if err := s.endRestoredRuns(ctx, tx); err != nil {
		return err
	}
	return forgetRestoredWaits(ctx, tx)
}

func runsHave(ctx context.Context, tx *sql.Tx, column string) (bool, error) {
	var has bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pragma_table_info('routine_runs') WHERE name = ?)`, column).Scan(&has)
	return has, err
}

func forgetRestoredWaits(ctx context.Context, tx *sql.Tx) error {
	if waits, err := runsHave(ctx, tx, "wait_reason"); err != nil || !waits {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE routine_runs SET wait_reason = '', wait_until = NULL WHERE wait_reason <> '' AND state IN ('done', 'failed')`)
	return err
}

func (s *Service) endRestoredRuns(ctx context.Context, tx *sql.Tx) error {
	open, err := ids(ctx, tx, `SELECT id FROM routine_runs WHERE acceptance <> '' AND state IN ('starting', 'running') ORDER BY id`)
	if err != nil {
		return err
	}
	known, err := runsHave(ctx, tx, "continued")
	if err != nil {
		return err
	}
	for _, run := range open {
		var routine int64
		var again int
		if err := tx.QueryRowContext(ctx, `UPDATE routine_runs SET state = 'failed', error_code = ?, error_reason = '', finished_at = ?
			WHERE id = ? RETURNING routine_id`, string(apierr.CodeRoutineEffectsUnknown), s.stamp(), run).Scan(&routine); err != nil {
			return err
		}
		if err := s.pauseEnded(ctx, tx, routine, run); err != nil {
			return err
		}
		if known {
			if err := tx.QueryRowContext(ctx, `SELECT json_array_length(continued) FROM routine_runs WHERE id = ?`, run).Scan(&again); err != nil {
				return err
			}
			if err := forgetAsked(ctx, tx, routine); err != nil {
				return err
			}
		}
		if err := s.tellOwner(ctx, tx, routine, run, again, RunFailed); err != nil {
			return err
		}
		if err := prune(ctx, tx, routine); err != nil {
			return err
		}
	}
	return nil
}
