package routines

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"taskto.ai/taskto/internal/schedule"
)

// RunNow records a run and its recovery job atomically. The scheduler starts the turn.
func (s *Service) RunNow(ctx context.Context, workspace, user, id int64) (Run, error) {
	var result Run
	err := s.tx(ctx, func(tx *sql.Tx) error {
		if err := ownsIn(ctx, tx, workspace, user, id); err != nil {
			return err
		}
		if s.sch == nil {
			return errors.New("routine scheduler unavailable")
		}
		now := s.clock().UTC()
		res, err := tx.ExecContext(ctx, `UPDATE routines SET last_manual_run_at = ? WHERE id = ? AND `+mine+`
			AND (last_manual_run_at IS NULL OR last_manual_run_at <= ?)`, now.Format(timeFormat), id, workspace, user, now.Add(-time.Minute).Format(timeFormat))
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrBusy
		}
		var runID int64
		err = tx.QueryRowContext(ctx, `INSERT INTO routine_runs (routine_id, occurrence, state, started_at)
			VALUES (?, 'manual:' || hex(randomblob(16)), 'starting', ?) RETURNING id`, id, now.Format(timeFormat)).Scan(&runID)
		if err != nil {
			return err
		}
		_, err = s.sch.Schedule(ctx, tx, schedule.Job{Kind: KindFinish, UserID: user, WorkspaceID: workspace,
			DedupeKey: finishKey(runID), Payload: jobPayload("run", runID), RunAt: now})
		if err != nil {
			return err
		}
		result = Run{ID: runID, State: RunStarting, StartedAt: now.Format(timeFormat)}
		return nil
	})
	return result, err
}
