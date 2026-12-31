package routines

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/schedule"
)

func EndRestored(ctx context.Context, tx *sql.Tx) error { return New(nil).endRestored(ctx, tx) }

func (s *Service) endRestored(ctx context.Context, tx *sql.Tx) error {
	cutoff := s.clock()
	s = New(s.db).WithClock(func() time.Time { return cutoff })
	if err := s.Enable(schedule.New(s.db, nil, schedule.Options{Clock: s.clock})); err != nil {
		return err
	}
	if known, err := runsHave(ctx, tx, "acceptance"); err != nil || !known {
		return err
	}
	if err := s.endRestoredRuns(ctx, tx); err != nil {
		return err
	}
	if err := forgetRestoredWaits(ctx, tx); err != nil {
		return err
	}
	return s.skipRestoredOccurrences(ctx, tx)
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
	for _, run := range open {
		var routine int64
		if err := tx.QueryRowContext(ctx, `UPDATE routine_runs SET state = 'failed', error_code = ?, error_reason = '', finished_at = ?
			WHERE id = ? RETURNING routine_id`, string(apierr.CodeRoutineEffectsUnknown), s.stamp(), run).Scan(&routine); err != nil {
			return err
		}
		if err := s.pauseEnded(ctx, tx, routine, run); err != nil {
			return err
		}
		if err := s.tellOwner(ctx, tx, routine, run, RunFailed); err != nil {
			return err
		}
		if err := prune(ctx, tx, routine); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) skipRestoredOccurrences(ctx context.Context, tx *sql.Tx) error {
	due, err := ids(ctx, tx, `SELECT r.id FROM routines r JOIN scheduled_jobs j ON j.kind = ? AND j.user_id = r.owner_id AND j.dedupe_key = 'routine:' || r.id
		WHERE r.cli_account <> '' AND j.state IN ('pending', 'running') AND j.run_at <= ? ORDER BY r.id`, string(KindRun), s.stamp())
	if err != nil {
		return err
	}
	for _, id := range due {
		if err := s.moveOn(ctx, tx, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) moveOn(ctx context.Context, tx *sql.Tx, id int64) error {
	var owner int64
	if err := tx.QueryRowContext(ctx, `SELECT owner_id FROM routines WHERE id = ?`, id).Scan(&owner); err != nil {
		return err
	}
	r, err := s.scan(tx.QueryRowContext(ctx, `SELECT `+columns+` FROM routines WHERE routines.id = ?`, id))
	if err != nil {
		return err
	}
	err = s.arm(ctx, tx, owner, r, true)
	if !errors.Is(err, ErrEnded) && !errors.Is(err, ErrCalendar) {
		return err
	}
	if _, cancelErr := s.sch.Cancel(ctx, tx, owner, KindRun, runKey(id)); cancelErr != nil || errors.Is(err, ErrCalendar) {
		return cancelErr
	}
	return s.pauseEnded(ctx, tx, id, 0)
}
