package apps

import (
	"context"
	"database/sql"
	"encoding/json"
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
	after, err := s.storedCatchUpCursor(ctx, job.ID)
	if err != nil {
		return err
	}
	for {
		next, more, err := s.catchUpNext(ctx, job, tried, after)
		if err != nil {
			return endedCatchUp(err)
		}
		if !more {
			return nil
		}
		after = next
	}
}

func (s *Service) catchUpNext(ctx context.Context, job schedule.Job, tried map[catchUpWait]bool, after catchUpWait) (catchUpWait, bool, error) {
	var wait catchUpWait
	var found, attempted bool
	err := s.write(ctx, func(tx *sql.Tx) error {
		wait, found = catchUpWait{}, false
		if err := s.holdCatchUp(ctx, tx, job); err != nil {
			return err
		}
		w, ok, err := s.nextCatchUpWait(ctx, tx, after, tried)
		if err != nil || !ok {
			return err
		}
		wait, found = w, true
		return s.rememberCatchUpCursor(ctx, tx, job.ID, wait)
	})
	if err != nil || !found {
		if errors.Is(err, errCatchUpEnded) {
			return catchUpWait{}, false, err
		}
		return catchUpWait{}, false, err
	}
	tried[wait] = true
	attempted = true
	err = s.write(ctx, func(tx *sql.Tx) error {
		if err := s.holdCatchUp(ctx, tx, job); err != nil {
			return err
		}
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
		return catchUpWait{}, false, err
	}
	if err != nil {
		if !attempted || ctx.Err() != nil {
			return catchUpWait{}, false, err
		}
		slog.Warn("apps: a reminder catch-up could not serve a wait", "user", wait.user, "workspace", wait.workspace, "app", wait.app, "err", err)
		return wait, true, nil
	}
	return wait, found, nil
}

func (s *Service) nextCatchUpWait(ctx context.Context, tx *sql.Tx, after catchUpWait, tried map[catchUpWait]bool) (catchUpWait, bool, error) {
	cur := after
	wrapped := false
	for {
		w, ok, err := oneCatchUpWait(ctx, tx, cur, wrapped)
		if err != nil {
			return catchUpWait{}, false, err
		}
		if !ok {
			if wrapped {
				return catchUpWait{}, false, nil
			}
			wrapped = true
			cur = catchUpWait{}
			continue
		}
		if !tried[w] {
			return w, true, nil
		}
		if wrapped {
			return catchUpWait{}, false, nil
		}
		cur = w
	}
}

func oneCatchUpWait(ctx context.Context, tx *sql.Tx, after catchUpWait, wrapped bool) (catchUpWait, bool, error) {
	var w catchUpWait
	q := `SELECT user_id, workspace_id, app_id FROM app_reminder_catch_ups ORDER BY user_id, workspace_id, app_id LIMIT 1`
	args := []any{}
	if !wrapped {
		q = `SELECT user_id, workspace_id, app_id FROM app_reminder_catch_ups
			WHERE user_id > ? OR (user_id = ? AND workspace_id > ?) OR (user_id = ? AND workspace_id = ? AND app_id > ?)
			ORDER BY user_id, workspace_id, app_id LIMIT 1`
		args = []any{after.user, after.user, after.workspace, after.user, after.workspace, after.app}
	}
	err := tx.QueryRowContext(ctx, q, args...).Scan(&w.user, &w.workspace, &w.app)
	if errors.Is(err, sql.ErrNoRows) {
		return catchUpWait{}, false, nil
	}
	return w, err == nil, err
}

func (s *Service) storedCatchUpCursor(ctx context.Context, jobID int64) (catchUpWait, error) {
	var raw sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT payload FROM scheduled_jobs WHERE id = ?`, jobID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return catchUpWait{}, nil
	}
	if err != nil {
		return catchUpWait{}, err
	}
	return catchUpCursor(json.RawMessage(raw.String)), nil
}

func catchUpCursor(raw json.RawMessage) catchUpWait {
	var body struct {
		After [3]int64 `json:"after"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return catchUpWait{}
	}
	return catchUpWait{user: body.After[0], workspace: body.After[1], app: body.After[2]}
}

func (s *Service) rememberCatchUpCursor(ctx context.Context, tx *sql.Tx, jobID int64, w catchUpWait) error {
	raw, err := json.Marshal(struct {
		After [3]int64 `json:"after"`
	}{After: [3]int64{w.user, w.workspace, w.app}})
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE scheduled_jobs SET payload = ? WHERE id = ?`, string(raw), jobID)
	return err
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
