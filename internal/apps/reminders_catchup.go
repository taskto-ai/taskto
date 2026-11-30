package apps

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"

	"taskto.ai/taskto/internal/schedule"
)

var errCatchUpEnded = errors.New("the catch-up no longer holds its claim or its person is disabled")

type catchUpWait struct {
	workspace, app int64
}

func (s *Service) catchUpReminders(ctx context.Context, job schedule.Job) error {
	tried := map[catchUpWait]bool{}
	for {
		more, err := s.catchUpNext(ctx, job, tried)
		if err != nil {
			return endedCatchUp(err)
		}
		if !more {
			break
		}
	}
	return endedCatchUp(s.write(ctx, func(tx *sql.Tx) error {
		if err := s.holdCatchUp(ctx, tx, job); err != nil {
			return err
		}
		var waiting bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM app_reminder_catch_ups WHERE user_id = ?)`, job.UserID).Scan(&waiting); err != nil || !waiting {
			return err
		}
		return s.armCatchUp(ctx, tx, job.UserID, job.WorkspaceID)
	}))
}

func (s *Service) catchUpNext(ctx context.Context, job schedule.Job, tried map[catchUpWait]bool) (bool, error) {
	var wait catchUpWait
	var found bool
	err := s.write(ctx, func(tx *sql.Tx) error {
		wait, found = catchUpWait{}, false
		if err := s.holdCatchUp(ctx, tx, job); err != nil {
			return err
		}
		waits, err := s.catchUpWaits(ctx, tx, job)
		if err != nil {
			return err
		}
		for _, w := range waits {
			if !tried[w] {
				wait, found = w, true
				break
			}
		}
		if !found {
			return nil
		}
		tried[wait] = true
		sc, _, _, err := s.syncAppRows(ctx, tx, wait.app, job.UserID, 0, 0)
		if err != nil || sc != nil && len(sc.skipped) > 0 {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM app_reminder_catch_ups WHERE user_id = ? AND workspace_id = ? AND app_id = ?`,
			job.UserID, wait.workspace, wait.app)
		return err
	})
	if err != nil && found && wait.workspace != job.WorkspaceID && !errors.Is(err, errCatchUpEnded) && ctx.Err() == nil {
		slog.Warn("apps: a catch-up could not serve another workspace's wait", "user", job.UserID, "workspace", wait.workspace, "app", wait.app, "err", err)
		return true, nil
	}
	return found && err == nil, err
}

func (s *Service) catchUpWaits(ctx context.Context, tx *sql.Tx, job schedule.Job) ([]catchUpWait, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT workspace_id, app_id FROM app_reminder_catch_ups WHERE user_id = ?
		ORDER BY workspace_id <> ?, workspace_id, app_id`, job.UserID, job.WorkspaceID)
	if err != nil {
		return nil, err
	}
	var waits []catchUpWait
	for rows.Next() {
		var w catchUpWait
		if err := rows.Scan(&w.workspace, &w.app); err != nil {
			_ = rows.Close()
			return nil, err
		}
		waits = append(waits, w)
	}
	return waits, errors.Join(rows.Err(), rows.Close())
}

func endedCatchUp(err error) error {
	if errors.Is(err, errCatchUpEnded) {
		return nil
	}
	return err
}

func (s *Service) holdCatchUp(ctx context.Context, tx *sql.Tx, job schedule.Job) error {
	holds, err := s.sched.Holds(ctx, tx, job)
	if err != nil {
		return err
	}
	if !holds {
		return errCatchUpEnded
	}
	off, err := s.access.DisabledTx(ctx, tx, job.UserID)
	if err != nil {
		return err
	}
	if off {
		return errCatchUpEnded
	}
	return nil
}
