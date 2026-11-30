package apps

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"taskto.ai/taskto/internal/schedule"
)

var errCatchUpEnded = errors.New("the catch-up no longer holds its claim or its person is disabled")

type catchUpProgress struct {
	Workspace int64 `json:"workspace,omitempty"`
	App       int64 `json:"app,omitempty"`
	Skipped   bool  `json:"skipped,omitempty"`
}

func (s *Service) catchUpReminders(ctx context.Context, job schedule.Job) error {
	var progress catchUpProgress
	if json.Unmarshal(job.Payload, &progress) != nil {
		progress = catchUpProgress{}
	}
	workspaces, err := s.catchUpWorkspaces(ctx, job)
	if err != nil {
		return err
	}
	for _, workspaceID := range workspaces {
		if workspaceID < progress.Workspace {
			continue
		}
		if workspaceID > progress.Workspace {
			progress = catchUpProgress{Workspace: workspaceID}
		}
		apps, err := scanIDs(ctx, s.db, workspaceMemberApps, workspaceID, job.UserID)
		if err != nil {
			return err
		}
		for _, id := range apps {
			if id > progress.App {
				if err := s.catchUpApp(ctx, job, &progress, id); err != nil {
					return endedCatchUp(err)
				}
			}
		}
		if err := s.write(ctx, func(tx *sql.Tx) error {
			if err := s.holdCatchUp(ctx, tx, job); err != nil || progress.Skipped {
				return err
			}
			_, err := tx.ExecContext(ctx, `DELETE FROM app_reminder_catch_ups WHERE user_id = ? AND workspace_id = ?`, job.UserID, workspaceID)
			return err
		}); err != nil {
			return endedCatchUp(err)
		}
	}
	return endedCatchUp(s.write(ctx, func(tx *sql.Tx) error {
		if err := s.holdCatchUp(ctx, tx, job); err != nil {
			return err
		}
		for _, workspaceID := range workspaces {
			var waiting bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM app_reminder_catch_ups WHERE user_id = ? AND workspace_id = ?)`,
				job.UserID, workspaceID).Scan(&waiting); err != nil {
				return err
			}
			if waiting {
				return s.armCatchUp(ctx, tx, job.UserID, job.WorkspaceID)
			}
		}
		return nil
	}))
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

func (s *Service) catchUpApp(ctx context.Context, job schedule.Job, progress *catchUpProgress, appID int64) error {
	next := *progress
	err := s.write(ctx, func(tx *sql.Tx) error {
		if err := s.holdCatchUp(ctx, tx, job); err != nil {
			return err
		}
		sc, err := s.syncAppRows(ctx, tx, appID, job.UserID)
		if err != nil {
			return err
		}
		next.App = appID
		next.Skipped = next.Skipped || sc != nil && len(sc.skipped) > 0
		payload, err := json.Marshal(next)
		if err != nil {
			return err
		}
		return s.sched.Checkpoint(ctx, tx, job, payload)
	})
	if err == nil {
		*progress = next
	}
	return err
}

func (s *Service) catchUpWorkspaces(ctx context.Context, job schedule.Job) ([]int64, error) {
	waiting, err := scanIDs(ctx, s.db, `SELECT workspace_id FROM app_reminder_catch_ups WHERE user_id = ? ORDER BY workspace_id`, job.UserID)
	if err != nil {
		return nil, err
	}
	workspaces := []int64{job.WorkspaceID}
	for _, id := range waiting {
		if id == job.WorkspaceID {
			continue
		}
		switch other, err := s.sched.Find(ctx, s.db, job.UserID, KindReminderCatchUp, reminderCatchUpKey(id)); {
		case errors.Is(err, schedule.ErrNotFound):
		case err != nil:
			return nil, err
		case other.State == schedule.StatePending || other.State == schedule.StateRunning:
			continue
		}
		workspaces = append(workspaces, id)
	}
	slices.Sort(workspaces)
	return workspaces, nil
}
