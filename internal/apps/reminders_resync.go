package apps

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"taskto.ai/taskto/internal/schedule"
)

const KindReminderResync schedule.Kind = "app.reminder-resync"

var (
	resyncBatchRows  = 200
	resyncRunBatches = 25
)

func resyncKey(workspaceID int64) string { return fmt.Sprintf("workspace:%d", workspaceID) }

func (s *Service) queueReminderResync(ctx context.Context, tx *sql.Tx, ownerID, workspaceID int64) error {
	_, err := s.sched.Reschedule(ctx, tx, schedule.Job{
		Kind: KindReminderResync, UserID: ownerID, WorkspaceID: workspaceID,
		DedupeKey: resyncKey(workspaceID), RunAt: s.sched.Now(),
	})
	return err
}

func (s *Service) RequestAppReminderResync(ctx context.Context, tx *sql.Tx, actorID, _, appID int64) error {
	if s.sched == nil {
		return nil
	}
	sc, found, err := s.reminderScopeOf(ctx, tx, appID)
	if err != nil || !found || len(sc.def.Reminders) == 0 {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO app_reminder_resyncs (workspace_id, app_id) VALUES (?, ?)
		ON CONFLICT (app_id) WHERE app_id IS NOT NULL DO UPDATE SET workspace_id = excluded.workspace_id, app_after = 0, row_after = 0`,
		sc.workspaceID, appID); err != nil {
		return err
	}
	return s.queueReminderResync(ctx, tx, actorID, sc.workspaceID)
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
			INSERT INTO app_reminder_resyncs (workspace_id, user_id) VALUES (?, ?)
			ON CONFLICT (workspace_id, user_id) WHERE user_id IS NOT NULL DO UPDATE SET app_after = 0, row_after = 0`,
			workspaceID, userID); err != nil {
			return err
		}
		if err := s.queueReminderResync(ctx, tx, userID, workspaceID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) ReconcileReminderResyncs(ctx context.Context) error {
	if s.sched == nil {
		return nil
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		type waiting struct{ workspace, owner int64 }
		rows, err := tx.QueryContext(ctx, `
			SELECT r.workspace_id, (
				SELECT m.user_id FROM memberships m WHERE m.workspace_id = r.workspace_id
				ORDER BY m.role = 'admin' DESC, m.created_at, m.user_id LIMIT 1)
			FROM (SELECT DISTINCT workspace_id FROM app_reminder_resyncs) r
			WHERE NOT EXISTS (
				SELECT 1 FROM scheduled_jobs j
				WHERE j.kind = ? AND j.workspace_id = r.workspace_id AND j.state IN ('pending', 'running'))`, string(KindReminderResync))
		if err != nil {
			return err
		}
		var queue []waiting
		for rows.Next() {
			var w waiting
			var owner sql.NullInt64
			if err := rows.Scan(&w.workspace, &owner); err != nil {
				_ = rows.Close()
				return err
			}
			if owner.Valid {
				w.owner = owner.Int64
				queue = append(queue, w)
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, w := range queue {
			if err := s.queueReminderResync(ctx, tx, w.owner, w.workspace); err != nil {
				return err
			}
		}
		return nil
	})
}

type resyncStep struct {
	id   int64
	done bool
}

func (s *Service) resyncReminders(ctx context.Context, job schedule.Job) error {
	var failed error
	cursor := int64(0)
	for range resyncRunBatches {
		if err := ctx.Err(); err != nil {
			return err
		}
		var step resyncStep
		err := s.write(ctx, func(tx *sql.Tx) (err error) {
			step, err = s.resyncBatch(ctx, tx, job.WorkspaceID, cursor)
			return err
		})
		switch {
		case err != nil && step.id == 0:
			return err
		case err != nil:
			failed = errors.Join(failed, fmt.Errorf("reminder resync %d: %w", step.id, err))
			cursor = step.id + 1
		case step.id == 0:
			return failed
		case step.done:
			cursor = step.id + 1
		}
	}
	if failed != nil {
		return failed
	}
	return s.continueReminderResync(ctx, job)
}

func (s *Service) continueReminderResync(ctx context.Context, job schedule.Job) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if holds, err := s.sched.Holds(ctx, tx, job); err != nil || !holds {
			return err
		}
		var pending bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM app_reminder_resyncs WHERE workspace_id = ?)`, job.WorkspaceID).
			Scan(&pending); err != nil || !pending {
			return err
		}
		return s.queueReminderResync(ctx, tx, job.UserID, job.WorkspaceID)
	})
}

func (s *Service) resyncBatch(ctx context.Context, tx *sql.Tx, workspaceID, from int64) (resyncStep, error) {
	var (
		step               resyncStep
		appID, userID      sql.NullInt64
		appAfter, rowAfter int64
	)
	err := tx.QueryRowContext(ctx, `
		SELECT id, app_id, user_id, app_after, row_after FROM app_reminder_resyncs
		WHERE workspace_id = ? AND id >= ? ORDER BY id LIMIT 1`, workspaceID, from).
		Scan(&step.id, &appID, &userID, &appAfter, &rowAfter)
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
		if last, rows, err = s.syncAppRows(ctx, tx, app, forUser, rowAfter, resyncBatchRows); err != nil {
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
