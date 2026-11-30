package apps

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"taskto.ai/taskto/internal/schedule"
)

const KindReminderResync schedule.Kind = "app.reminder-resync"

const resyncKey = "all"

var (
	resyncBatchRows  = 200
	resyncRunBatches = 25
	resyncTries      = 5
	resyncRetryAfter = time.Minute
)

func (s *Service) queueReminderResync(ctx context.Context, tx *sql.Tx, workspaceID int64) error {
	return s.queueReminderResyncAt(ctx, tx, workspaceID, s.sched.Now())
}

func (s *Service) queueReminderResyncAt(ctx context.Context, tx *sql.Tx, workspaceID int64, at time.Time) error {
	var owner int64
	if err := tx.QueryRowContext(ctx, `SELECT min(id) FROM users`).Scan(&owner); err != nil {
		return err
	}
	_, err := s.sched.Reschedule(ctx, tx, schedule.Job{
		Kind: KindReminderResync, UserID: owner, WorkspaceID: workspaceID,
		DedupeKey: resyncKey, RunAt: at,
	})
	return err
}

func (s *Service) RequestAppReminderResync(ctx context.Context, tx *sql.Tx, _, appID int64) error {
	if s.sched == nil {
		return nil
	}
	sc, found, err := s.reminderScopeOf(ctx, tx, appID)
	if err != nil || !found || len(sc.def.Reminders) == 0 {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO app_reminder_resyncs (workspace_id, app_id, requested_ms) VALUES (?, ?, ?)
		ON CONFLICT (app_id) WHERE app_id IS NOT NULL DO UPDATE SET
			workspace_id = excluded.workspace_id, app_after = 0, row_after = 0, failures = 0,
			requested_ms = max(requested_ms, excluded.requested_ms)`,
		sc.workspaceID, appID, s.sched.Now().UnixMilli()); err != nil {
		return err
	}
	return s.queueReminderResync(ctx, tx, sc.workspaceID)
}

func (s *Service) RequestUserReminderResync(ctx context.Context, tx *sql.Tx, userID int64) error {
	if s.sched == nil {
		return nil
	}
	workspaces, err := scanIDs(ctx, tx, `SELECT workspace_id FROM memberships WHERE user_id = ? ORDER BY workspace_id`, userID)
	if err != nil {
		return err
	}
	for _, workspaceID := range workspaces {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO app_reminder_resyncs (workspace_id, user_id, requested_ms) VALUES (?, ?, ?)
			ON CONFLICT (workspace_id, user_id) WHERE user_id IS NOT NULL DO UPDATE SET
				app_after = 0, row_after = 0, failures = 0, requested_ms = max(requested_ms, excluded.requested_ms)`,
			workspaceID, userID, s.sched.Now().UnixMilli()); err != nil {
			return err
		}
	}
	if len(workspaces) == 0 {
		return nil
	}
	return s.queueReminderResync(ctx, tx, workspaces[0])
}

func (s *Service) ReconcileReminderResyncs(ctx context.Context) error {
	if s.sched == nil {
		return nil
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		var workspaceID int64
		err := tx.QueryRowContext(ctx, `SELECT workspace_id FROM app_reminder_resyncs ORDER BY id LIMIT 1`).Scan(&workspaceID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return s.queueReminderResync(ctx, tx, workspaceID)
	})
}

type resyncStep struct {
	id   int64
	done bool
}

func (s *Service) resyncReminders(ctx context.Context, job schedule.Job) error {
	failed := false
	cursor := int64(0)
	for range resyncRunBatches {
		if err := ctx.Err(); err != nil {
			return err
		}
		var (
			step       resyncStep
			superseded bool
		)
		err := s.write(ctx, func(tx *sql.Tx) (err error) {
			holds, err := s.sched.Holds(ctx, tx, job)
			if err != nil {
				return err
			}
			if !holds {
				superseded = true
				return nil
			}
			step, err = s.resyncBatch(ctx, tx, cursor)
			return err
		})
		switch {
		case superseded:
			return nil
		case err != nil && step.id == 0:
			return err
		case err != nil:
			failed = true
			cursor = step.id + 1
			if err := s.failResync(ctx, job, step.id, err); err != nil {
				return err
			}
		case step.id == 0:
			if failed {
				return s.continueReminderResync(ctx, job, resyncRetryAfter)
			}
			return nil
		case step.done:
			cursor = step.id + 1
		}
	}
	return s.continueReminderResync(ctx, job, 0)
}

func (s *Service) failResync(ctx context.Context, job schedule.Job, id int64, cause error) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if holds, err := s.sched.Holds(ctx, tx, job); err != nil || !holds {
			return err
		}
		var tries int
		err := tx.QueryRowContext(ctx, `UPDATE app_reminder_resyncs SET failures = failures + 1 WHERE id = ? RETURNING failures`, id).Scan(&tries)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if tries < resyncTries {
			slog.Warn("apps: a reminder re-sync failed and will be tried again", "request", id, "tries", tries, "err", cause)
			return nil
		}
		slog.Error("apps: a reminder re-sync was set aside after its tries", "request", id, "tries", tries, "err", cause)
		_, err = tx.ExecContext(ctx, `DELETE FROM app_reminder_resyncs WHERE id = ?`, id)
		return err
	})
}

func (s *Service) continueReminderResync(ctx context.Context, job schedule.Job, after time.Duration) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if holds, err := s.sched.Holds(ctx, tx, job); err != nil || !holds {
			return err
		}
		var pending bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM app_reminder_resyncs)`).Scan(&pending); err != nil || !pending {
			return err
		}
		return s.queueReminderResyncAt(ctx, tx, job.WorkspaceID, s.sched.Now().Add(after))
	})
}

func (s *Service) resyncBatch(ctx context.Context, tx *sql.Tx, from int64) (resyncStep, error) {
	var (
		step                          resyncStep
		workspaceID                   int64
		appID, userID                 sql.NullInt64
		appAfter, rowAfter, requested int64
	)
	err := tx.QueryRowContext(ctx, `
		SELECT id, workspace_id, app_id, user_id, app_after, row_after, requested_ms FROM app_reminder_resyncs
		WHERE id >= ? ORDER BY id LIMIT 1`, from).
		Scan(&step.id, &workspaceID, &appID, &userID, &appAfter, &rowAfter, &requested)
	if errors.Is(err, sql.ErrNoRows) {
		return resyncStep{}, nil
	}
	if err != nil {
		return resyncStep{}, err
	}
	app, forUser := appID.Int64, userID.Int64
	if userID.Valid {
		if app, err = nextReminderApp(ctx, tx, workspaceID, forUser, appAfter); err != nil {
			return step, err
		}
		if app != appAfter {
			rowAfter = 0
		}
	}
	var (
		last int64
		rows int
	)
	if app != 0 {
		if last, rows, err = s.syncAppRows(ctx, tx, app, forUser, rowAfter, resyncBatchRows, time.UnixMilli(requested)); err != nil {
			return step, err
		}
	}
	switch {
	case rows == resyncBatchRows:
		_, err = tx.ExecContext(ctx, `UPDATE app_reminder_resyncs SET app_after = ?, row_after = ? WHERE id = ?`,
			max(appAfter, app), last, step.id)
	case userID.Valid && app != 0:
		_, err = tx.ExecContext(ctx, `UPDATE app_reminder_resyncs SET app_after = ?, row_after = 0 WHERE id = ?`, app+1, step.id)
	default:
		step.done = true
		_, err = tx.ExecContext(ctx, `DELETE FROM app_reminder_resyncs WHERE id = ?`, step.id)
	}
	return step, err
}

func nextReminderApp(ctx context.Context, tx *sql.Tx, workspaceID, userID, after int64) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `
		SELECT r.app_id FROM app_rows r JOIN apps a ON a.id = r.app_id JOIN spaces sp ON sp.id = a.space_id
		WHERE sp.workspace_id = ? AND r.created_by = ? AND r.deleted_at IS NULL AND r.app_id >= ?
		ORDER BY r.app_id LIMIT 1`, workspaceID, userID, after).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}
