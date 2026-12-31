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
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/schedule"
	"taskto.ai/taskto/internal/unattended"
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
	recoverAfter     = 2 * pollEvery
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
	GoOn(ctx context.Context, g conversations.GoOn) error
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

func runJob(r Routine, owner int64, next time.Time) schedule.Job {
	return schedule.Job{Kind: KindRun, UserID: owner, WorkspaceID: r.WorkspaceID, DedupeKey: runKey(r.ID),
		Payload: jobPayload("routine", r.ID), RunAt: next}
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
	next, err := r.next(s.clock())
	if replace && err != nil {
		return err
	}
	if s.sch == nil {
		return nil
	}
	if r.PausedAt != nil {
		_, err := s.sch.Cancel(ctx, q, owner, KindRun, runKey(r.ID))
		return err
	}
	if errors.Is(err, ErrEnded) {
		return nil
	}
	if err != nil {
		return err
	}
	j := runJob(r, owner, next)
	if replace {
		_, err := s.sch.Reschedule(ctx, q, j)
		return err
	}
	return s.ensure(ctx, q, j)
}

func ids(ctx context.Context, q querier, query string, args ...any) ([]int64, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		out = append(out, id)
	}
	return out, errors.Join(rows.Err(), rows.Close())
}

func (s *Service) disarm(ctx context.Context, tx *sql.Tx, owner, routine int64) error {
	if s.sch == nil {
		return nil
	}
	open, err := ids(ctx, tx, `SELECT id FROM routine_runs WHERE routine_id = ? AND state IN ('starting', 'running')`, routine)
	if err != nil {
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

func (s *Service) cancelStarting(ctx context.Context, tx *sql.Tx, owner, routine int64) error {
	if s.sch == nil {
		return nil
	}
	unsent, err := ids(ctx, tx, `SELECT id FROM routine_runs WHERE routine_id = ? AND state = 'starting' AND occurrence NOT LIKE 'manual:%' AND NOT `+hasTurn+`
		AND NOT EXISTS (SELECT 1 FROM conversations c WHERE c.origin = 'routine-run:' || routine_runs.id AND c.origin_submission IS NOT NULL)`, routine)
	if err != nil {
		return err
	}
	for _, id := range unsent {
		if _, err = tx.ExecContext(ctx, `DELETE FROM routine_runs WHERE id = ? AND routine_id = ?`, id, routine); err != nil {
			return err
		}
		if _, err := s.sch.Cancel(ctx, tx, owner, KindFinish, finishKey(id)); err != nil {
			return err
		}
	}
	return nil
}

type runRow struct {
	Waiting      string
	WaitCount    int
	Attempt      int
	ID, Routine  int64
	State, Code  string
	Reason       string
	Conversation sql.NullInt64
	Submission   sql.NullInt64
	Approved     sql.NullInt64
	StartedAt    time.Time
	Context      string
	Refused      string
	Acceptance   string
	Sent         bool
	WaitReason   string
	WaitUntil    sql.NullTime
	Worked       time.Duration
	Continued    int
	FinishedAt   sql.NullTime
}

func (run runRow) unlessSent(code string) string {
	if run.Sent {
		return string(apierr.CodeRoutineEffectsUnknown)
	}
	return code
}

var (
	errCancelled = errors.New("the run was cancelled before its turn was sent")
	errOverlap   = errors.New("the routine's previous run is still going")
)

func lost(err error) error {
	if errors.Is(err, schedule.ErrClaimLost) {
		return nil
	}
	return err
}

func (s *Service) tx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) claimed(ctx context.Context, job schedule.Job, fn func(tx *sql.Tx) error) error {
	return lost(s.tx(ctx, func(tx *sql.Tx) error {
		if err := s.sch.Claim(ctx, tx, job); err != nil {
			return err
		}
		return fn(tx)
	}))
}

func (s *Service) loadForRun(ctx context.Context, q querier, workspace, owner, id int64) (Routine, bool, error) {
	r, err := s.scan(q.QueryRowContext(ctx, `SELECT `+columns+` FROM routines
		WHERE routines.id = ? AND routines.workspace_id = ? AND routines.owner_id = ?`, id, workspace, owner))
	if errors.Is(err, sql.ErrNoRows) {
		return Routine{}, false, nil
	}
	return r, err == nil, err
}

const hasTurn = `EXISTS (SELECT 1 FROM unattended_turns t WHERE t.kind = 'routine' AND (t.item = CAST(routine_runs.id AS TEXT) OR t.item >= routine_runs.id || ':' AND t.item < routine_runs.id || ';'))`

const sentTurn = `(rr.cli_ran = 1 OR EXISTS (SELECT 1 FROM unattended_turns t WHERE t.kind = 'routine' AND (t.item = CAST(rr.id AS TEXT) OR t.item >= rr.id || ':' AND t.item < rr.id || ';') AND t.state <> 'ended' AND t.launches > 0))`

const runColumns = `rr.id, rr.routine_id, rr.state, rr.error_code, rr.conversation_id, rr.submission_id, coalesce(rr.resumed_at,rr.started_at),rr.waiting,rr.wait_count, rr.approved_version, rr.context, rr.refused_class, rr.acceptance, ` + sentTurn + `, rr.error_reason, rr.wait_reason, coalesce(rr.wait_until, ''), rr.worked_ms, rr.attempt, json_array_length(rr.continued), coalesce(rr.finished_at, '')`

func moment(text string) (sql.NullTime, error) {
	if text == "" {
		return sql.NullTime{}, nil
	}
	at, err := time.Parse(timeFormat, text)
	return sql.NullTime{Time: at, Valid: err == nil}, err
}

func scanRun(row scanner) (runRow, error) {
	var run runRow
	var started, until, finished string
	var worked int64
	if err := row.Scan(&run.ID, &run.Routine, &run.State, &run.Code, &run.Conversation, &run.Submission, &started, &run.Waiting, &run.WaitCount, &run.Approved, &run.Context, &run.Refused, &run.Acceptance, &run.Sent, &run.Reason, &run.WaitReason, &until, &worked, &run.Attempt, &run.Continued, &finished); err != nil {
		return runRow{}, err
	}
	run.Worked = time.Duration(worked) * time.Millisecond
	var err error
	if run.WaitUntil, err = moment(until); err != nil {
		return runRow{}, err
	}
	if run.FinishedAt, err = moment(finished); err != nil {
		return runRow{}, err
	}
	at, err := time.Parse(timeFormat, started)
	run.StartedAt = at
	return run, err
}

func (s *Service) open(ctx context.Context, job schedule.Job, id int64, check *outcome) (Routine, runRow, error) {
	var r Routine
	var run runRow
	err := s.claimed(ctx, job, func(tx *sql.Tx) error {
		var found bool
		var err error
		if r, found, err = s.loadForRun(ctx, tx, job.WorkspaceID, job.UserID, id); err != nil || !found || r.PausedAt != nil {
			return err
		}
		err = s.canStart(ctx, tx, job.UserID, r)
		refused, isRefused := refusalCode(err)
		if err != nil && !isRefused {
			return err
		}
		occurrence := runKey(r.ID) + ":" + job.Occurrence()
		known, err := s.occurrenceKnown(ctx, tx, occurrence)
		if err != nil {
			return err
		}
		if !known {
			if refused == "" && check == nil && r.Precheck != "" {
				return errCheckedStale
			}
			busy, err := s.activeRun(ctx, tx, r.ID)
			if err != nil {
				return err
			}
			if busy {
				return errOverlap
			}
			calls, err := s.callsInWindow(ctx, tx, r.ID)
			if err != nil {
				return err
			}
			if calls >= MaxCallsPerDay {
				return s.trip(ctx, tx, r.ID, PauseCalls, 0)
			}
		}
		context := ""
		if check != nil {
			context = check.Context
			if err := s.applyCheck(ctx, tx, r.ID, *check); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO routine_runs (routine_id, occurrence, state, started_at, context, acceptance) VALUES (?, ?, 'starting', ?, ?, ?)
			ON CONFLICT (occurrence) DO NOTHING`, r.ID, occurrence, s.stamp(), context, r.accepted()); err != nil {
			return err
		}
		if run, err = scanRun(tx.QueryRowContext(ctx, `SELECT `+runColumns+` FROM routine_runs rr WHERE rr.occurrence = ? AND rr.routine_id = ?`, occurrence, r.ID)); err != nil {
			return err
		}
		if run.State != RunStarting {
			return nil
		}
		if err := forgetAsked(ctx, tx, r.ID); err != nil {
			return err
		}
		if refused != "" {
			run.State = RunFailed
			return s.close(ctx, tx, run.ID, r.ID, RunFailed, run.unlessSent(refused))
		}
		if check != nil && check.FailCode != "" {
			run.State = RunFailed
			return s.close(ctx, tx, run.ID, r.ID, RunFailed, check.FailCode)
		}
		return s.track(ctx, tx, job.UserID, r, &run)
	})
	return r, run, err
}

func (s *Service) track(ctx context.Context, tx *sql.Tx, owner int64, r Routine, run *runRow) error {
	err := s.ensure(ctx, tx, s.finishJob(run.ID, owner, r.WorkspaceID, s.clock().Add(recoverAfter)))
	if !errors.Is(err, schedule.ErrTooMany) {
		return err
	}
	slog.Warn("routines: no room in the scheduler to follow a run; it is recorded as failed", "routine", r.ID, "run", run.ID)
	run.State = RunFailed
	return s.close(ctx, tx, run.ID, r.ID, RunFailed, string(apierr.CodeRoutineStartFailed))
}

func (s *Service) run(ctx context.Context, job schedule.Job) error {
	id, err := payloadID(job, "routine")
	if err != nil {
		return err
	}
	r, found, err := s.loadForRun(ctx, s.db, job.WorkspaceID, job.UserID, id)
	if err != nil || !found || r.PausedAt != nil {
		return err
	}
	refused, err := s.checkScheduled(ctx, job.UserID, r)
	if err != nil {
		return err
	}
	check, next, err := s.gate(ctx, job, r, refused != "")
	if err != nil {
		return err
	}
	switch next {
	case stepSkip:
		return s.rearm(ctx, job, r)
	case stepDone:
		return nil
	}
	opened, run, err := s.open(ctx, job, id, check)
	if errors.Is(err, errOverlap) {
		return s.rearm(ctx, job, r)
	}
	if err != nil || run.ID == 0 {
		return err
	}
	if run.State == RunStarting {
		if err := s.drive(ctx, job, opened, run); err != nil {
			return err
		}
	}
	return s.rearm(ctx, job, opened)
}

type step int

const (
	stepOpen step = iota
	stepSkip
	stepDone
)

func (s *Service) gate(ctx context.Context, job schedule.Job, r Routine, refused bool) (*outcome, step, error) {
	known, err := s.occurrenceKnown(ctx, s.db, runKey(r.ID)+":"+job.Occurrence())
	if err != nil || known {
		return nil, stepOpen, err
	}
	if r.pastEnd(s.clock()) {
		return nil, stepSkip, nil
	}
	busy, err := s.activeRun(ctx, s.db, r.ID)
	if err != nil {
		return nil, stepOpen, err
	}
	if busy {
		return nil, stepSkip, nil
	}
	if r.Precheck == "" || refused {
		return nil, stepOpen, nil
	}
	if next, err := s.reserveAttempt(ctx, job, r); err != nil || next != stepOpen {
		return nil, next, err
	}
	o := s.runCheck(ctx, job.WorkspaceID, job.UserID, r.Precheck)
	if ctx.Err() != nil {
		return nil, stepDone, ctx.Err()
	}
	o.Version = r.Version
	if o.State != CheckNothingNew {
		return &o, stepOpen, nil
	}
	return nil, stepDone, s.claimed(ctx, job, func(tx *sql.Tx) error {
		if err := s.applyCheck(ctx, tx, r.ID, o); err != nil {
			return err
		}
		return s.rearmIn(ctx, tx, job, r)
	})
}

func (s *Service) reserveAttempt(ctx context.Context, job schedule.Job, r Routine) (step, error) {
	next := stepDone
	err := s.claimed(ctx, job, func(tx *sql.Tx) error {
		var version int64
		var paused *string
		if err := tx.QueryRowContext(ctx, `SELECT version, paused_at FROM routines WHERE id = ?`, r.ID).Scan(&version, &paused); err != nil {
			return err
		}
		if paused != nil {
			return nil
		}
		if version != r.Version {
			return errCheckedStale
		}
		busy, err := s.activeRun(ctx, tx, r.ID)
		if err != nil {
			return err
		}
		next = stepOpen
		if busy {
			next = stepSkip
		}
		return nil
	})
	return next, err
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

func (s *Service) guard(job schedule.Job, run runRow) func(context.Context, *sql.Tx) error {
	return func(ctx context.Context, tx *sql.Tx) error {
		if err := s.sch.Claim(ctx, tx, job); err != nil {
			return err
		}
		var open bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM routine_runs WHERE id = ? AND routine_id = ? AND state = 'starting')`,
			run.ID, run.Routine).Scan(&open); err != nil {
			return err
		}
		if !open {
			return errCancelled
		}
		current, err := s.ownedRoutine(ctx, tx, job.WorkspaceID, job.UserID, run.Routine)
		if err != nil {
			return err
		}
		if run.Approved.Valid && current.Version != run.Approved.Int64 {
			return ErrChanged
		}
		if !current.stillAccepts(run) {
			return ErrAcceptance
		}
		if err = s.canStart(ctx, tx, job.UserID, current); err != nil {
			return err
		}
		return s.admitRun(ctx, tx, run.Routine, run.ID)
	}
}

func isRefusal(err error) bool {
	var why refusal
	return errors.As(err, &why)
}

func (s *Service) drive(ctx context.Context, job schedule.Job, r Routine, run runRow) error {
	started, code, err := s.begin(ctx, job, r, run)
	if errors.Is(err, errCancelled) || errors.Is(err, schedule.ErrClaimLost) {
		return nil
	}
	var why refusal
	if errors.As(err, &why) {
		return s.refuse(ctx, job, r, run, why)
	}
	if err != nil {
		return err
	}
	return s.record(ctx, job, r, run, started, code)
}

func (s *Service) begin(ctx context.Context, job schedule.Job, r Routine, run runRow) (*conversations.Started, string, error) {
	switch {
	case strings.HasPrefix(r.Model.Provider, providers.CLIProviderPrefix) && r.Model.Account == "":
		return nil, string(apierr.CodeRoutineModelCLI), nil
	case !r.stillAccepts(run):
		return nil, run.unlessSent(string(apierr.CodeRoutineAcceptance)), nil
	case s.starter == nil:
		return nil, string(apierr.CodeRoutineAgentUnavailable), nil
	}
	if run.Approved.Valid && run.Approved.Int64 != r.Version {
		return nil, string(apierr.CodeRoutineChanged), nil
	}
	model, code, err := s.runModel(ctx, job.UserID, r, run)
	if ctx.Err() != nil {
		return nil, "", ctx.Err()
	}
	if err != nil {
		slog.Warn("routines: the models could not be listed for a run; trying again", "routine", r.ID, "run", run.ID, "err", err)
		return nil, "", nil
	}
	if code != "" {
		return nil, code, nil
	}
	started, err := s.starter.Start(ctx, conversations.Start{
		Workspace: r.WorkspaceID,
		User:      job.UserID,
		Origin:    conversations.Origin{Kind: "routine", Key: originKey(run.ID), RoutineID: r.ID},
		Title:     runTitle(r, s.clock()),
		Model:     model,
		Prompt:    withContext(r.Prompt, run.ID, run.Context),
		Tools:     true,
		Private:   run.Context != "",
		Guard:     s.guard(job, run),
	})
	refused, isRefused := refusalCode(err)
	switch {
	case err == nil:
		return &started, "", nil
	case isRefused:
		return nil, run.unlessSent(refused), nil
	case ctx.Err() != nil:
		return nil, "", ctx.Err()
	case errors.Is(err, conversations.ErrNotMember):
		return nil, "", schedule.ErrAccessLost
	case errors.Is(err, access.ErrDisabled):
		return nil, "", schedule.ErrOwnerDisabled
	case errors.Is(err, schedule.ErrOwnerDisabled), errors.Is(err, schedule.ErrAccessLost), errors.Is(err, schedule.ErrClaimLost), errors.Is(err, errCancelled), isRefusal(err):
		return nil, "", err
	case errors.Is(err, ErrChanged):
		return nil, string(apierr.CodeRoutineChanged), nil
	case errors.Is(err, conversations.ErrModelUnknown):
		return nil, string(apierr.CodeRoutineModelUnknown), nil
	case isDenied(err):
		return nil, deniedCode(err), nil
	case isBudgetExceeded(err):
		return nil, string(apierr.CodeRoutineBudgetHit), nil
	case errors.Is(err, conversations.ErrRuntimeOff):
		return nil, string(apierr.CodeRoutineAgentUnavailable), nil
	case errors.Is(err, conversations.ErrRuntimeDown), isInstanceFull(err):
		return nil, "", nil
	}
	slog.Warn("routines: a run could not be started", "routine", r.ID, "run", run.ID, "err", err)
	return nil, string(apierr.CodeRoutineStartFailed), nil
}

func (s *Service) record(ctx context.Context, job schedule.Job, r Routine, run runRow, started *conversations.Started, code string) error {
	return s.claimed(ctx, job, func(tx *sql.Tx) error {
		switch {
		case started != nil:
			res, err := tx.ExecContext(ctx, `UPDATE routine_runs SET state = 'running', conversation_id = ?, submission_id = ?, started_at = ?
				WHERE id = ? AND routine_id = ? AND state = 'starting'`, started.Conversation.ID, started.Submission, s.stamp(), run.ID, r.ID)
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err != nil || n == 0 {
				return err
			}
			return s.poll(ctx, tx, job, run)
		case code != "":
			if err := s.closeUnsent(ctx, tx, run.ID, r.ID, code); err != nil {
				return err
			}
			if job.Kind == KindRun {
				_, err := s.sch.Cancel(ctx, tx, job.UserID, KindFinish, finishKey(run.ID))
				return err
			}
		case job.Kind == KindFinish && s.clock().Sub(run.StartedAt) >= RunLimit:
			return s.closeUnsent(ctx, tx, run.ID, r.ID, string(apierr.CodeRoutineAgentUnavailable))
		case job.Kind == KindFinish:
			return s.poll(ctx, tx, job, run)
		}
		return nil
	})
}

func (s *Service) closeUnsent(ctx context.Context, tx *sql.Tx, run, routine int64, code string) error {
	var now runRow
	err := tx.QueryRowContext(ctx, `SELECT `+sentTurn+` FROM routine_runs rr WHERE rr.id = ? AND rr.routine_id = ?`, run, routine).Scan(&now.Sent)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.close(ctx, tx, run, routine, RunFailed, now.unlessSent(code))
}

func (s *Service) poll(ctx context.Context, tx *sql.Tx, job schedule.Job, run runRow) error {
	_, err := s.sch.Reschedule(ctx, tx, s.finishJob(run.ID, job.UserID, job.WorkspaceID, s.clock().Add(pollEvery)))
	return err
}

func (s *Service) rearm(ctx context.Context, job schedule.Job, r Routine) error {
	return s.claimed(ctx, job, func(tx *sql.Tx) error { return s.rearmIn(ctx, tx, job, r) })
}

func (s *Service) rearmIn(ctx context.Context, tx *sql.Tx, job schedule.Job, r Routine) error {
	after := s.clock()
	if job.RunAt.After(after) {
		after = job.RunAt
	}
	next, err := r.next(after)
	if errors.Is(err, ErrEnded) {
		return s.finishSchedule(ctx, tx, job, r.ID)
	}
	if err != nil {
		return schedule.Permanent(err)
	}
	_, err = s.sch.Reschedule(ctx, tx, runJob(r, job.UserID, next))
	return err
}

func (s *Service) finishSchedule(ctx context.Context, tx *sql.Tx, job schedule.Job, routine int64) error {
	if _, err := s.sch.Cancel(ctx, tx, job.UserID, KindRun, runKey(routine)); err != nil {
		return err
	}
	var final *int64
	err := tx.QueryRowContext(ctx, `UPDATE routines SET final_run_id = (
		SELECT id FROM routine_runs WHERE routine_id = ? AND state IN ('starting', 'running') ORDER BY occurrence = ? DESC, id DESC LIMIT 1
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

func (s *Service) close(ctx context.Context, tx *sql.Tx, run, routine int64, state, code string) error {
	code, reason, _ := strings.Cut(code, reasonSeparator)
	res, err := tx.ExecContext(ctx, `UPDATE routine_runs SET state = ?,
		error_code = CASE WHEN ? = 'failed' AND ? = ? AND refused_class <> '' THEN ? ELSE ? END, error_reason = ?, finished_at = ?, wait_reason = '', wait_until = NULL,
		asked = CASE WHEN ? THEN asked ELSE '' END
		WHERE id = ? AND routine_id = ? AND state IN ('starting', 'running')`, state,
		state, code, string(apierr.CodeRoutineRunFailed), string(apierr.CodeAgentApprovalUnavailable), code, reason, s.stamp(), continuable(code), run, routine)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return err
	}
	if err := unattended.StopItems(ctx, tx, runRow{ID: run}.work(), string(apierr.CodeRoutineRunOver)); err != nil {
		return err
	}
	var again int
	if err := tx.QueryRowContext(ctx, `SELECT json_array_length(continued) FROM routine_runs WHERE id = ?`, run).Scan(&again); err != nil {
		return err
	}
	if again == 0 {
		if err := s.noteFinish(ctx, tx, routine, run, state, code); err != nil {
			return err
		}
	}
	if err := s.pauseEnded(ctx, tx, routine, run); err != nil {
		return err
	}
	if err := s.tellOwner(ctx, tx, routine, run, again, state); err != nil {
		return err
	}
	if err := forgetAsked(ctx, tx, routine); err != nil {
		return err
	}
	return prune(ctx, tx, routine)
}

func prune(ctx context.Context, tx *sql.Tx, routine int64) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM routine_runs WHERE routine_id = ? AND state IN ('done', 'failed')
		AND id NOT IN (SELECT id FROM routine_runs WHERE routine_id = ? AND state IN ('done', 'failed') ORDER BY id DESC LIMIT ?)`, routine, routine, MaxRuns)
	return err
}

func (s *Service) tellOwner(ctx context.Context, tx *sql.Tx, routine, run int64, again int, state string) error {
	var owner, workspace int64
	var mode string
	var requested bool
	if err := tx.QueryRowContext(ctx, `SELECT r.owner_id, r.workspace_id, r.notify, rr.notify_requested
		FROM routines r JOIN routine_runs rr ON rr.routine_id = r.id WHERE r.id = ? AND rr.id = ?`, routine, run).
		Scan(&owner, &workspace, &mode, &requested); err != nil {
		return err
	}
	kind := ""
	if mode == NotifyAlways {
		kind = notifications.KindRoutineFinished
	} else if state == RunFailed {
		kind = notifications.KindRoutineFailed
	} else if mode == NotifyAgent && requested {
		kind = notifications.KindRoutineFinished
	}
	if kind == "" {
		return nil
	}
	key := finishKey(run)
	if again > 0 {
		key += ":" + strconv.Itoa(again)
	}
	return notifications.Add(ctx, tx, notifications.Notice{UserID: owner, WorkspaceID: workspace, Kind: kind,
		Ref: notifications.Ref{Routine: routine, Run: run}, DedupeKey: key})
}

func (s *Service) finish(ctx context.Context, job schedule.Job) error {
	id, err := payloadID(job, "run")
	if err != nil {
		return err
	}
	run, found, err := s.loadRun(ctx, job.WorkspaceID, job.UserID, id)
	if err != nil || !found {
		return err
	}
	switch run.State {
	case RunStarting:
		return s.resume(ctx, job, run)
	case RunRunning:
		return s.watch(ctx, job, run)
	}
	return nil
}

func (s *Service) resume(ctx context.Context, job schedule.Job, run runRow) error {
	r, found, err := s.loadForRun(ctx, s.db, job.WorkspaceID, job.UserID, run.Routine)
	if err != nil || !found {
		return err
	}
	return s.drive(ctx, job, r, run)
}

func (s *Service) watch(ctx context.Context, job schedule.Job, run runRow) error {
	if run.waitsForLimit() {
		return s.followLimit(ctx, job, run)
	}
	if run.continuing() {
		return s.followContinue(ctx, job, run)
	}
	if run.Waiting != "" {
		return s.followWait(ctx, job, run)
	}
	if !run.Conversation.Valid || !run.Submission.Valid {
		return s.decide(ctx, job, run, conversations.Outcome{Settled: true, Result: conversations.TurnFailed})
	}
	out, err := s.outcome(ctx, job, run)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		out = conversations.Outcome{}
		if errors.Is(err, conversations.ErrGone) && run.Acceptance == "" {
			out = conversations.Outcome{Settled: true, Result: conversations.TurnEffectsUnknown}
		}
	}
	if !out.Settled || out.Result == conversations.TurnApprovalExpired {
		if _, err := s.readWait(ctx, job.UserID, run); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			slog.Warn("routines: whether a run waits for its owner could not be read; trying again", "run", run.ID, "err", err)
		}
	}
	return s.decide(ctx, job, run, out)
}

func (s *Service) again(ctx context.Context, job schedule.Job, run runRow) error {
	return s.claimed(ctx, job, func(tx *sql.Tx) error { return s.poll(ctx, tx, job, run) })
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

func (s *Service) stop(ctx context.Context, job schedule.Job, run runRow) error {
	if s.starter == nil {
		return nil
	}
	err := s.starter.Stop(ctx, s.ref(job, run))
	if errors.Is(err, conversations.ErrGone) || errors.Is(err, conversations.ErrNotFound) {
		return nil
	}
	return err
}

type armed struct {
	id, workspace, owner int64
}

func (s *Service) Reconcile(ctx context.Context) error {
	if s.sch == nil {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, workspace_id, owner_id FROM routines WHERE paused_at IS NULL AND final_run_id IS NULL ORDER BY id`)
	if err != nil {
		return err
	}
	var live []armed
	for rows.Next() {
		var a armed
		if err := rows.Scan(&a.id, &a.workspace, &a.owner); err != nil {
			_ = rows.Close()
			return err
		}
		live = append(live, a)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, a := range live {
		err := s.tx(ctx, func(tx *sql.Tx) error {
			r, found, err := s.loadForRun(ctx, tx, a.workspace, a.owner, a.id)
			if err != nil || !found || r.PausedAt != nil {
				return err
			}
			return s.arm(ctx, tx, a.owner, r, false)
		})
		if errors.Is(err, ErrCalendar) {
			slog.Warn("routines: a stored calendar can't be read", "routine", a.id)
			continue
		}
		if errors.Is(err, schedule.ErrTooMany) {
			slog.Warn("routines: no room in the scheduler to arm a routine; its owner's next change arms it", "routine", a.id)
			continue
		}
		if err != nil {
			return fmt.Errorf("routine %d: %w", a.id, err)
		}
	}
	return s.reconcileFinishes(ctx)
}

func (s *Service) reconcileFinishes(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT rr.id, routines.workspace_id, routines.owner_id FROM routine_runs rr
		JOIN routines ON routines.id = rr.routine_id WHERE rr.state IN ('starting', 'running') ORDER BY rr.id`)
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
		err := s.tx(ctx, func(tx *sql.Tx) error { return s.ensure(ctx, tx, j) })
		if errors.Is(err, schedule.ErrTooMany) {
			slog.Warn("routines: no room in the scheduler to follow a run", "run", a.id)
			continue
		}
		if err != nil {
			return fmt.Errorf("run %d: %w", a.id, err)
		}
	}
	return nil
}

func (s *Service) followWait(ctx context.Context, j schedule.Job, run runRow) error {
	return s.claimed(ctx, j, func(tx *sql.Tx) error {
		var waiting string
		err := tx.QueryRowContext(ctx, `SELECT waiting FROM routine_runs WHERE id=? AND state='running'`, run.ID).Scan(&waiting)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if waiting != "" {
			active, err := conversations.RoutineWaiting(ctx, tx, s.sch, j.UserID, run.Conversation.Int64, run.ID, waiting)
			if err != nil {
				return err
			}
			if !active {
				return s.endWait(ctx, tx, run)
			}
		}
		return s.poll(ctx, tx, j, run)
	})
}

func (s *Service) endWait(ctx context.Context, tx *sql.Tx, run runRow) error {
	now, found, err := runningRun(ctx, tx, run)
	if err != nil || !found {
		return err
	}
	code := string(apierr.CodeRoutineRunFailed)
	if now.Code == string(apierr.CodeRoutineBudgetHit) {
		code = now.Code
	}
	return s.close(ctx, tx, now.ID, now.Routine, RunFailed, code)
}
