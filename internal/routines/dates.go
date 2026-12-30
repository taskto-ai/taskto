package routines

import (
	"context"
	"database/sql"
	"time"

	"taskto.ai/taskto/internal/schedule"
)

func (r Routine) bounded() bool {
	return r.OnceOn != "" || r.EndDate != ""
}

func (r Routine) pastEnd(at time.Time) bool {
	if r.EndDate == "" {
		return false
	}
	loc, err := time.LoadLocation(r.Calendar.Zone)
	return err != nil || at.In(loc).Format(time.DateOnly) > r.EndDate
}

func (r Routine) next(after time.Time) (time.Time, error) {
	if r.OnceOn != "" {
		if len(r.OnceOn) != len(time.DateOnly) || r.EndDate != "" || len(r.Calendar.Days) != 0 || r.Calendar.At == "" {
			return time.Time{}, ErrCalendar
		}
		wall, err := time.Parse("2006-01-02 15:04", r.OnceOn+" "+r.Calendar.At)
		if err != nil {
			return time.Time{}, ErrCalendar
		}
		loc, err := time.LoadLocation(r.Calendar.Zone)
		if err != nil {
			return time.Time{}, ErrCalendar
		}
		at := schedule.LocalTime(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), loc).UTC()
		if at.Before(schedule.MinRunAt) || at.After(schedule.MaxRunAt) {
			return time.Time{}, ErrCalendar
		}
		if !at.After(after) {
			return time.Time{}, ErrEnded
		}
		return at, nil
	}
	if r.EndDate != "" {
		date, err := time.Parse(time.DateOnly, r.EndDate)
		if err != nil || date.Before(schedule.MinRunAt) || date.After(schedule.MaxRunAt) {
			return time.Time{}, ErrCalendar
		}
	}
	at, err := r.Calendar.Next(after)
	if err != nil {
		return time.Time{}, ErrCalendar
	}
	if r.pastEnd(at) {
		return time.Time{}, ErrEnded
	}
	return at, nil
}

func (s *Service) finishSchedule(ctx context.Context, tx *sql.Tx, job schedule.Job, routine int64) error {
	if _, err := s.sch.Cancel(ctx, tx, job.UserID, KindRun, runKey(routine)); err != nil {
		return err
	}
	var final *int64
	err := tx.QueryRowContext(ctx, `UPDATE routines SET final_run_id = (
		SELECT id FROM routine_runs WHERE routine_id = ? AND occurrence = ? AND state IN ('starting', 'running')
	) WHERE id = ? RETURNING final_run_id`, routine, runKey(routine)+":"+job.Occurrence(), routine).Scan(&final)
	if err != nil || final != nil {
		return err
	}
	return s.pauseEnded(ctx, tx, routine, 0)
}

func (s *Service) pauseEnded(ctx context.Context, tx *sql.Tx, routine, run int64) error {
	at := s.stamp()
	_, err := tx.ExecContext(ctx, `UPDATE routines SET paused_at = ?, updated_at = ?, version = version + 1, final_run_id = NULL
		WHERE id = ? AND paused_at IS NULL AND (? = 0 OR final_run_id = ?)`, at, at, routine, run, run)
	return err
}
