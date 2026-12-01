package routines

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/schedule"
)

const (
	KindRun    schedule.Kind = "routine.run"
	KindFinish schedule.Kind = "routine.finish"

	RunStarting = "starting"
	RunRunning  = "running"
	RunDone     = "done"
	RunFailed   = "failed"

	RunLimit = 30 * time.Minute

	pollEvery        = 30 * time.Second
	outcomeWait      = 20 * time.Second
	settledStatus    = "done"
	conversationName = 200
	titleSeparator   = " · "
	dateFormat       = "2006-01-02"
)

type Starter interface {
	Start(ctx context.Context, st conversations.Start) (conversations.Started, error)
	Outcome(ctx context.Context, ref conversations.Ref, submission int64, wait time.Duration) (conversations.Outcome, error)
	Stop(ctx context.Context, ref conversations.Ref) error
}

func (s *Service) Enable(sch *schedule.Service) error {
	if err := sch.Register(KindRun, s.run); err != nil {
		return err
	}
	if err := sch.Register(KindFinish, s.finish); err != nil {
		return err
	}
	s.sch = sch
	return nil
}

func (s *Service) SetConversations(starter Starter) { s.starter = starter }

func runKey(routine int64) string { return "routine:" + strconv.FormatInt(routine, 10) }

func finishKey(run int64) string { return "run:" + strconv.FormatInt(run, 10) }

func originKey(run int64) string { return "routine-run:" + strconv.FormatInt(run, 10) }

func jobPayload(name string, id int64) json.RawMessage {
	body, _ := json.Marshal(map[string]int64{name: id})
	return body
}

func payloadID(job schedule.Job, name string) (int64, error) {
	var payload map[string]int64
	if err := json.Unmarshal(job.Payload, &payload); err != nil || payload[name] <= 0 {
		return 0, schedule.Permanent(errors.New("a routine job has no " + name))
	}
	return payload[name], nil
}

func (s *Service) runJob(r Routine, owner int64, after time.Time) (schedule.Job, bool) {
	next, err := r.Calendar.Next(after)
	if err != nil {
		return schedule.Job{}, false
	}
	return schedule.Job{Kind: KindRun, UserID: owner, WorkspaceID: r.WorkspaceID, DedupeKey: runKey(r.ID),
		Payload: jobPayload("routine", r.ID), RunAt: next}, true
}

func (s *Service) finishJob(run, owner, workspace int64, at time.Time) schedule.Job {
	return schedule.Job{Kind: KindFinish, UserID: owner, WorkspaceID: workspace, DedupeKey: finishKey(run),
		Payload: jobPayload("run", run), RunAt: at}
}

func (s *Service) ensure(ctx context.Context, q schedule.DBTX, j schedule.Job) error {
	found, err := s.sch.Find(ctx, q, j.UserID, j.Kind, j.DedupeKey)
	switch {
	case errors.Is(err, schedule.ErrNotFound):
	case err != nil:
		return err
	case found.State == schedule.StatePending || found.State == schedule.StateRunning:
		return nil
	}
	_, err = s.sch.Reschedule(ctx, q, j)
	return err
}

func (s *Service) arm(ctx context.Context, q schedule.DBTX, owner int64, r Routine, replace bool) error {
	if s.sch == nil {
		return nil
	}
	if r.PausedAt != nil {
		_, err := s.sch.Cancel(ctx, q, owner, KindRun, runKey(r.ID))
		return err
	}
	j, ok := s.runJob(r, owner, s.clock())
	if !ok {
		return nil
	}
	if replace {
		_, err := s.sch.Reschedule(ctx, q, j)
		return err
	}
	return s.ensure(ctx, q, j)
}

func (s *Service) disarm(ctx context.Context, tx *sql.Tx, owner, routine int64) error {
	if s.sch == nil {
		return nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM routine_runs WHERE routine_id = ? AND state IN ('starting', 'running')`, routine)
	if err != nil {
		return err
	}
	var open []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		open = append(open, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, id := range open {
		if _, err := s.sch.Cancel(ctx, tx, owner, KindFinish, finishKey(id)); err != nil {
			return err
		}
	}
	_, err = s.sch.Cancel(ctx, tx, owner, KindRun, runKey(routine))
	return err
}

type runRow struct {
	ID, Routine  int64
	State        string
	Conversation sql.NullInt64
	Submission   sql.NullInt64
	StartedAt    time.Time
}

func (s *Service) tx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) loadForRun(ctx context.Context, workspace, owner, id int64) (Routine, bool, error) {
	r, err := s.scan(s.db.QueryRowContext(ctx, `SELECT `+columns+` FROM routines
		WHERE routines.id = ? AND routines.workspace_id = ? AND routines.owner_id = ?`, id, workspace, owner))
	if errors.Is(err, sql.ErrNoRows) {
		return Routine{}, false, nil
	}
	return r, err == nil, err
}

const runColumns = `rr.id, rr.routine_id, rr.state, rr.conversation_id, rr.submission_id, rr.started_at`

func scanRun(row scanner) (runRow, error) {
	var run runRow
	var started string
	if err := row.Scan(&run.ID, &run.Routine, &run.State, &run.Conversation, &run.Submission, &started); err != nil {
		return runRow{}, err
	}
	at, err := time.Parse(timeFormat, started)
	run.StartedAt = at
	return run, err
}

func (s *Service) openRun(ctx context.Context, r Routine, job schedule.Job) (runRow, error) {
	occurrence := runKey(r.ID) + ":" + job.Occurrence()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO routine_runs (routine_id, occurrence, state, started_at) VALUES (?, ?, 'starting', ?)
		ON CONFLICT (occurrence) DO NOTHING`, r.ID, occurrence, s.stamp()); err != nil {
		return runRow{}, err
	}
	return scanRun(s.db.QueryRowContext(ctx, `SELECT `+runColumns+` FROM routine_runs rr WHERE rr.occurrence = ? AND rr.routine_id = ?`, occurrence, r.ID))
}

func (s *Service) run(ctx context.Context, job schedule.Job) error {
	id, err := payloadID(job, "routine")
	if err != nil {
		return err
	}
	r, found, err := s.loadForRun(ctx, job.WorkspaceID, job.UserID, id)
	if err != nil || !found || r.PausedAt != nil {
		return err
	}
	run, err := s.openRun(ctx, r, job)
	if err != nil {
		return err
	}
	var started *conversations.Started
	code := ""
	if run.State == RunStarting {
		if started, code, err = s.begin(ctx, job.UserID, r, run); err != nil {
			return err
		}
	}
	return s.record(ctx, job, r, run, started, code)
}

func runTitle(r Routine, now time.Time) string {
	loc, err := time.LoadLocation(r.Calendar.Zone)
	if err != nil {
		loc = time.UTC
	}
	suffix := titleSeparator + now.In(loc).Format(dateFormat)
	title := []rune(r.Title)
	if room := conversationName - len([]rune(suffix)); len(title) > room {
		title = title[:room]
	}
	return strings.TrimSpace(string(title)) + suffix
}

func (s *Service) begin(ctx context.Context, owner int64, r Routine, run runRow) (*conversations.Started, string, error) {
	switch {
	case strings.HasPrefix(r.Model.Provider, providers.CLIProviderPrefix):
		return nil, string(apierr.CodeRoutineModelCLI), nil
	case s.starter == nil:
		return nil, string(apierr.CodeRoutineAgentUnavailable), nil
	}
	started, err := s.starter.Start(ctx, conversations.Start{
		Workspace: r.WorkspaceID,
		User:      owner,
		Origin:    conversations.Origin{Kind: "routine", Key: originKey(run.ID), RoutineID: r.ID},
		Title:     runTitle(r, s.clock()),
		Model:     agentrt.ModelRef{Provider: r.Model.Provider, ModelID: r.Model.ModelID},
		Prompt:    r.Prompt,
		Tools:     true,
	})
	switch {
	case err == nil:
		return &started, "", nil
	case ctx.Err() != nil:
		return nil, "", ctx.Err()
	case errors.Is(err, conversations.ErrNotMember):
		return nil, "", schedule.ErrAccessLost
	case errors.Is(err, access.ErrDisabled):
		return nil, "", schedule.ErrOwnerDisabled
	case errors.Is(err, conversations.ErrModelUnknown):
		return nil, string(apierr.CodeRoutineModelUnknown), nil
	case errors.Is(err, conversations.ErrRuntimeDown):
		return nil, string(apierr.CodeRoutineAgentUnavailable), nil
	}
	slog.Warn("routines: a run could not be started", "routine", r.ID, "run", run.ID, "err", err)
	return nil, string(apierr.CodeRoutineStartFailed), nil
}

func (s *Service) record(ctx context.Context, job schedule.Job, r Routine, run runRow, started *conversations.Started, code string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		switch {
		case started != nil:
			res, err := tx.ExecContext(ctx, `UPDATE routine_runs SET state = 'running', conversation_id = ?, submission_id = ?
				WHERE id = ? AND routine_id = ? AND state = 'starting'`, started.Conversation.ID, started.Submission, run.ID, r.ID)
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err != nil {
				return err
			} else if n == 1 {
				if _, err := s.sch.Reschedule(ctx, tx, s.finishJob(run.ID, job.UserID, r.WorkspaceID, s.clock().Add(pollEvery))); err != nil {
					return err
				}
			}
		case code != "":
			if err := s.close(ctx, tx, run.ID, r.ID, RunFailed, code); err != nil {
				return err
			}
		}
		holds, err := s.sch.Holds(ctx, tx, job)
		if err != nil || !holds {
			return err
		}
		after := s.clock()
		if job.RunAt.After(after) {
			after = job.RunAt
		}
		next, ok := s.runJob(r, job.UserID, after)
		if !ok {
			slog.Warn("routines: a calendar has no next time", "routine", r.ID)
			return nil
		}
		_, err = s.sch.Reschedule(ctx, tx, next)
		return err
	})
}

func (s *Service) close(ctx context.Context, tx *sql.Tx, run, routine int64, state, code string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE routine_runs SET state = ?, error_code = ?, finished_at = ?
		WHERE id = ? AND routine_id = ? AND state IN ('starting', 'running')`, state, code, s.stamp(), run, routine); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM routine_runs WHERE routine_id = ? AND state IN ('done', 'failed')
		AND id NOT IN (SELECT id FROM routine_runs WHERE routine_id = ? ORDER BY id DESC LIMIT ?)`, routine, routine, MaxRuns)
	return err
}

func (s *Service) finish(ctx context.Context, job schedule.Job) error {
	id, err := payloadID(job, "run")
	if err != nil {
		return err
	}
	run, found, err := s.loadRun(ctx, job.WorkspaceID, job.UserID, id)
	if err != nil || !found || run.State != RunRunning {
		return err
	}
	if !run.Conversation.Valid || !run.Submission.Valid {
		return s.end(ctx, job, run, RunFailed, string(apierr.CodeRoutineRunFailed))
	}
	out, err := s.outcome(ctx, job, run)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	switch {
	case err == nil && out.Settled && out.Status == settledStatus:
		return s.end(ctx, job, run, RunDone, "")
	case err == nil && out.Settled:
		return s.end(ctx, job, run, RunFailed, string(apierr.CodeRoutineRunFailed))
	case s.clock().Sub(run.StartedAt) >= RunLimit:
		s.stop(ctx, job, run)
		return s.end(ctx, job, run, RunFailed, string(apierr.CodeRoutineTimedOut))
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		holds, err := s.sch.Holds(ctx, tx, job)
		if err != nil || !holds {
			return err
		}
		_, err = s.sch.Reschedule(ctx, tx, s.finishJob(run.ID, job.UserID, job.WorkspaceID, s.clock().Add(pollEvery)))
		return err
	})
}

func (s *Service) loadRun(ctx context.Context, workspace, owner, id int64) (runRow, bool, error) {
	run, err := scanRun(s.db.QueryRowContext(ctx, `SELECT `+runColumns+` FROM routine_runs rr JOIN routines
		ON routines.id = rr.routine_id WHERE rr.id = ? AND routines.workspace_id = ? AND routines.owner_id = ?`, id, workspace, owner))
	if errors.Is(err, sql.ErrNoRows) {
		return runRow{}, false, nil
	}
	return run, err == nil, err
}

var errAgentOff = errors.New("the agent isn't available")

func (s *Service) ref(job schedule.Job, run runRow) conversations.Ref {
	return conversations.Ref{Workspace: job.WorkspaceID, User: job.UserID, Conversation: run.Conversation.Int64, OriginKey: originKey(run.ID)}
}

func (s *Service) outcome(ctx context.Context, job schedule.Job, run runRow) (conversations.Outcome, error) {
	if s.starter == nil {
		return conversations.Outcome{}, errAgentOff
	}
	return s.starter.Outcome(ctx, s.ref(job, run), run.Submission.Int64, outcomeWait)
}

func (s *Service) stop(ctx context.Context, job schedule.Job, run runRow) {
	if s.starter == nil {
		return
	}
	if err := s.starter.Stop(ctx, s.ref(job, run)); err != nil && ctx.Err() == nil {
		slog.Warn("routines: a run past its limit could not be stopped", "run", run.ID, "err", err)
	}
}

func (s *Service) end(ctx context.Context, job schedule.Job, run runRow, state, code string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		holds, err := s.sch.Holds(ctx, tx, job)
		if err != nil || !holds {
			return err
		}
		return s.close(ctx, tx, run.ID, run.Routine, state, code)
	})
}

type armed struct {
	id, workspace, owner int64
	calendar             string
}

func (s *Service) Reconcile(ctx context.Context) error {
	if s.sch == nil {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, workspace_id, owner_id, calendar FROM routines WHERE paused_at IS NULL ORDER BY id`)
	if err != nil {
		return err
	}
	var live []armed
	for rows.Next() {
		var a armed
		if err := rows.Scan(&a.id, &a.workspace, &a.owner, &a.calendar); err != nil {
			_ = rows.Close()
			return err
		}
		live = append(live, a)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, a := range live {
		var cal schedule.Calendar
		if err := json.Unmarshal([]byte(a.calendar), &cal); err != nil {
			slog.Warn("routines: a stored calendar can't be read", "routine", a.id)
			continue
		}
		r := Routine{ID: a.id, WorkspaceID: a.workspace, Calendar: cal}
		if err := s.tx(ctx, func(tx *sql.Tx) error { return s.arm(ctx, tx, a.owner, r, false) }); err != nil {
			return fmt.Errorf("routine %d: %w", a.id, err)
		}
	}
	return s.reconcileFinishes(ctx)
}

func (s *Service) reconcileFinishes(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT rr.id, routines.workspace_id, routines.owner_id FROM routine_runs rr
		JOIN routines ON routines.id = rr.routine_id WHERE rr.state = 'running' ORDER BY rr.id`)
	if err != nil {
		return err
	}
	var open []armed
	for rows.Next() {
		var a armed
		if err := rows.Scan(&a.id, &a.workspace, &a.owner); err != nil {
			_ = rows.Close()
			return err
		}
		open = append(open, a)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, a := range open {
		j := s.finishJob(a.id, a.owner, a.workspace, s.clock())
		if err := s.tx(ctx, func(tx *sql.Tx) error { return s.ensure(ctx, tx, j) }); err != nil {
			return fmt.Errorf("run %d: %w", a.id, err)
		}
	}
	return nil
}
