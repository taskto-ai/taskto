package apps

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/schedule"
)

var ErrScheduleNotFound = errors.New("the app has no such schedule")

type AppSchedule struct {
	Name      string            `json:"name"`
	Action    string            `json:"action"`
	Calendar  schedule.Calendar `json:"calendar"`
	Runner    *Author           `json:"runner,omitempty"`
	NextRunAt *string           `json:"next_run_at,omitempty"`
	LastRunAt *string           `json:"last_run_at,omitempty"`
	PausedAt  *string           `json:"paused_at,omitempty"`
	LastError string            `json:"last_error,omitempty"`
}

type AppSchedules struct {
	Schedules []AppSchedule `json:"schedules" apitypes:"nonnull"`
}

type scheduleRunner struct {
	index  int
	runner int64
}

func (s *Service) listSchedules(ctx context.Context, sp access.Space, a Actor, appID int64) (AppSchedules, error) {
	if err := may(sp, access.Read); err != nil {
		return AppSchedules{}, err
	}
	acc, err := s.appAccess(ctx, a, sp.ID, appID)
	if err != nil {
		return AppSchedules{}, err
	}
	cur, err := app(ctx, s.db, sp.ID, appID)
	if err != nil {
		return AppSchedules{}, err
	}
	out := AppSchedules{Schedules: []AppSchedule{}}
	if cur.liveDef == nil {
		if _, err := s.appAccess(ctx, a, sp.ID, appID); err != nil {
			return AppSchedules{}, err
		}
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT s.name, s.runner_id, coalesce(u.name, ''), s.paused_at, s.last_run_at, s.last_error
		FROM app_schedules s LEFT JOIN users u ON u.id = s.runner_id
		WHERE s.app_id = ? ORDER BY s.name`, appID)
	if err != nil {
		return AppSchedules{}, err
	}
	defer rows.Close()
	var running []scheduleRunner
	for rows.Next() {
		var name, runnerName string
		var runner sql.NullInt64
		var paused, lastRun, lastErr sql.NullString
		if err := rows.Scan(&name, &runner, &runnerName, &paused, &lastRun, &lastErr); err != nil {
			return AppSchedules{}, err
		}
		declared, ok := cur.liveDef.Schedules[name]
		if !ok {
			continue
		}
		view := AppSchedule{Name: name, Action: declared.Action, Calendar: declared.Calendar, LastError: lastErr.String}
		if lastRun.Valid {
			view.LastRunAt = &lastRun.String
		}
		if paused.Valid {
			view.PausedAt = &paused.String
		}
		if reviews(acc) {
			view.Runner = author(runner, runnerName, false, sql.NullString{})
		}
		out.Schedules = append(out.Schedules, view)
		if !paused.Valid && runner.Valid && s.sched != nil {
			running = append(running, scheduleRunner{index: len(out.Schedules) - 1, runner: runner.Int64})
		}
	}
	if err := rows.Err(); err != nil {
		return AppSchedules{}, err
	}
	if err := rows.Close(); err != nil {
		return AppSchedules{}, err
	}
	for _, r := range running {
		view := &out.Schedules[r.index]
		if view.NextRunAt, err = s.nextScheduledRun(ctx, sp.ID, appID, view.Name, r.runner); err != nil {
			return AppSchedules{}, err
		}
	}
	now, err := s.appAccess(ctx, a, sp.ID, appID)
	if err != nil {
		return AppSchedules{}, err
	}
	if !reviews(now) {
		for i := range out.Schedules {
			out.Schedules[i].Runner = nil
		}
	}
	return out, nil
}

func (s *Service) nextScheduledRun(ctx context.Context, spaceID, appID int64, name string, runner int64) (*string, error) {
	job, err := s.sched.Find(ctx, s.db, runner, KindScheduledAction, scheduleKey(appID, name))
	if errors.Is(err, schedule.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if job.SpaceID != spaceID || job.State != schedule.StatePending && job.State != schedule.StateRunning {
		return nil, nil
	}
	at := job.RunAt.UTC().Format(timeFormat)
	return &at, nil
}

func (s *Service) setSchedulePaused(ctx context.Context, sp access.Space, a Actor, appID int64, name string, paused bool) (AppSchedule, error) {
	err := s.write(ctx, func(tx *sql.Tx) error {
		acc, err := s.recheckApp(ctx, tx, a, sp.ID, appID)
		if err != nil {
			return err
		}
		if err := need(acc, access.CapPublish); err != nil {
			return err
		}
		if !paused {
			if err := need(acc, access.CapSubmit); err != nil {
				return err
			}
		}
		cur, err := app(ctx, tx, sp.ID, appID)
		if err != nil {
			return err
		}
		stored, err := storedSchedules(ctx, tx, appID)
		if err != nil {
			return err
		}
		st, known := stored[name]
		var declared Schedule
		var live bool
		if cur.liveDef != nil {
			declared, live = cur.liveDef.Schedules[name]
		}
		if !known || !live {
			return ErrScheduleNotFound
		}
		if st.paused == paused {
			return nil
		}
		if paused {
			return s.pauseSchedule(ctx, tx, appID, name, st)
		}
		return s.resumeSchedule(ctx, tx, sp, cur, name, declared, a.UserID)
	})
	if err != nil {
		return AppSchedule{}, err
	}
	list, err := s.listSchedules(ctx, sp, a, appID)
	if err != nil {
		return AppSchedule{}, err
	}
	for _, view := range list.Schedules {
		if view.Name == name {
			return view, nil
		}
	}
	return AppSchedule{}, ErrScheduleNotFound
}

func (s *Service) pauseSchedule(ctx context.Context, tx *sql.Tx, appID int64, name string, st storedSchedule) error {
	if _, err := tx.ExecContext(ctx, `UPDATE app_schedules SET paused_at = ? WHERE app_id = ? AND name = ?`, now(), appID, name); err != nil {
		return err
	}
	if s.sched == nil || !st.runner.Valid {
		return nil
	}
	_, err := s.sched.Cancel(ctx, tx, st.runner.Int64, KindScheduledAction, scheduleKey(appID, name))
	return err
}

func (s *Service) resumeSchedule(ctx context.Context, tx *sql.Tx, sp access.Space, cur App, name string, declared Schedule, runner int64) error {
	if _, err := tx.ExecContext(ctx, `
		UPDATE app_schedules SET paused_at = NULL, runner_id = ?, last_error = NULL WHERE app_id = ? AND name = ?`,
		runner, cur.ID, name); err != nil {
		return err
	}
	if s.sched == nil {
		return nil
	}
	return s.planSchedule(ctx, tx, scheduleSlot{
		app: cur.ID, name: name, runner: runner, space: sp.ID, workspace: sp.WorkspaceID,
		archived: cur.ArchivedAt != nil, checkDates: true,
	}, *cur.liveDef, declared)
}

func (s *Service) handleSchedules(w http.ResponseWriter, r *http.Request) {
	req, ok := parse(w, r, true)
	if !ok {
		return
	}
	out, err := s.listSchedules(r.Context(), req.space, req.actor, req.app)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Service) handlePauseSchedule(paused bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, ok := parse(w, r, true)
		if !ok {
			return
		}
		var body struct{}
		if !readJSON(w, r, &body) {
			return
		}
		out, err := s.setSchedulePaused(r.Context(), req.space, req.actor, req.app, r.PathValue("name"), paused)
		if err != nil {
			fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}
