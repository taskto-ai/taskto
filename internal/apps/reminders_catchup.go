package apps

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"

	"taskto.ai/taskto/internal/schedule"
)

var errCatchUpEnded = errors.New("the catch-up no longer holds its claim")

type catchUpWait struct {
	user, workspace, app int64
}

func (s *Service) catchUpReminders(ctx context.Context, job schedule.Job) error {
	tried := map[catchUpWait]bool{}
	for {
		more, err := s.catchUpNext(ctx, job, tried)
		if err != nil {
			return endedCatchUp(err)
		}
		if !more {
			return nil
		}
	}
}

func (s *Service) catchUpNext(ctx context.Context, job schedule.Job, tried map[catchUpWait]bool) (bool, error) {
	var wait catchUpWait
	var found, attempted bool
	err := s.write(ctx, func(tx *sql.Tx) error {
		wait, found, attempted = catchUpWait{}, false, false
		if err := s.holdCatchUp(ctx, tx, job); err != nil {
			return err
		}
		waits, err := s.catchUpWaits(ctx, tx)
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
		attempted = true
		off, err := s.access.DisabledTx(ctx, tx, wait.user)
		if err != nil || off {
			return err
		}
		sc, _, _, err := s.syncAppRows(ctx, tx, wait.app, wait.user, 0, 0)
		if err != nil || sc != nil && len(sc.skipped) > 0 {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM app_reminder_catch_ups WHERE user_id = ? AND workspace_id = ? AND app_id = ?`,
			wait.user, wait.workspace, wait.app)
		return err
	})
	if errors.Is(err, errCatchUpEnded) {
		return false, err
	}
	if err != nil {
		if !attempted || ctx.Err() != nil {
			return false, err
		}
		slog.Warn("apps: a reminder catch-up could not serve a wait", "user", wait.user, "workspace", wait.workspace, "app", wait.app, "err", err)
		return true, nil
	}
	return found, nil
}

func (s *Service) catchUpWaits(ctx context.Context, tx *sql.Tx) ([]catchUpWait, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT user_id, workspace_id, app_id FROM app_reminder_catch_ups
		ORDER BY user_id, workspace_id, app_id`)
	if err != nil {
		return nil, err
	}
	var waits []catchUpWait
	for rows.Next() {
		var w catchUpWait
		if err := rows.Scan(&w.user, &w.workspace, &w.app); err != nil {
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
	return nil
}
