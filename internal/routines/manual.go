package routines

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

func (s *Service) RunNow(ctx context.Context, workspace, user, id int64) (Run, error) {
	return s.runNow(ctx, workspace, user, id, nil)
}

func (s *Service) RunApproved(ctx context.Context, workspace, user, id, version int64) (Run, error) {
	return s.runNow(ctx, workspace, user, id, &version)
}

func (s *Service) runNow(ctx context.Context, workspace, user, id int64, approved *int64) (Run, error) {
	var result Run
	err := s.tx(ctx, func(tx *sql.Tx) error {
		routine, err := s.ownedRoutine(ctx, tx, workspace, user, id)
		if err != nil {
			return err
		}
		if err = s.canStart(ctx, tx, user, routine); err != nil {
			return err
		}
		if s.sch == nil {
			return errors.New("routine scheduler unavailable")
		}
		if approved != nil {
			var current int64
			if err := tx.QueryRowContext(ctx, `SELECT version FROM routines WHERE id = ?`, id).Scan(&current); err != nil {
				return err
			}
			if current != *approved {
				return ErrChanged
			}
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
		var reason string
		if err := tx.QueryRowContext(ctx, `SELECT paused_reason FROM routines WHERE id = ?`, id).Scan(&reason); err != nil {
			return err
		}
		if reason == PauseAdmin {
			return ErrAdminPaused
		}
		busy, err := s.activeRun(ctx, tx, id)
		if err != nil {
			return err
		}
		if busy {
			return ErrRunning
		}
		calls, err := s.callsInWindow(ctx, tx, id)
		if err != nil {
			return err
		}
		if calls >= MaxCallsPerDay {
			return ErrCallLimit
		}
		var runID int64
		err = tx.QueryRowContext(ctx, `INSERT INTO routine_runs (routine_id, occurrence, state, started_at, approved_version, acceptance)
			VALUES (?, 'manual:' || hex(randomblob(16)), 'starting', ?, ?, ?) RETURNING id`, id, now.Format(timeFormat), approved, routine.accepted()).Scan(&runID)
		if err != nil {
			return err
		}
		if err := forgetAsked(ctx, tx, id); err != nil {
			return err
		}
		_, err = s.sch.Schedule(ctx, tx, s.finishJob(runID, user, workspace, now))
		if err != nil {
			return err
		}
		result = Run{ID: runID, State: RunStarting, StartedAt: now.Format(timeFormat)}
		return nil
	})
	return result, err
}
