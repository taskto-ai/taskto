package routines

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/schedule"
	"taskto.ai/taskto/internal/unattended"
)

const (
	MaxAttempts   = 1 + conversations.MaxLimitWaits
	ContinueFor   = 7 * 24 * time.Hour
	continueLimit = 2 * time.Minute
)

var (
	ErrContinueOver     = apierr.New(http.StatusConflict, apierr.CodeRoutineContinueOver, "this run can no longer be continued")
	ErrContinueChanged  = apierr.New(http.StatusConflict, apierr.CodeRoutineContinueChanged, "the routine, its account or the sign-in changed since this run")
	ErrContinueMoved    = apierr.New(http.StatusConflict, apierr.CodeRoutineContinueMoved, "the run's conversation went on without it")
	ErrContinueStopping = apierr.New(http.StatusConflict, apierr.CodeRoutineContinueStopping, "the run's last attempt is still being stopped")
	ErrContinueSpace    = apierr.New(http.StatusConflict, apierr.CodeRoutineContinueSpace, "a space whose files this run had is no longer open to it")
	ErrContinueLimit    = apierr.New(http.StatusConflict, apierr.CodeRoutineContinueLimit, "the run used all its attempts", apierr.Params{"max": MaxAttempts})
	errAgentUnavailable = apierr.New(http.StatusServiceUnavailable, apierr.CodeRoutineAgentUnavailable, "the agent isn't available")
)

type Continued struct {
	At      string `json:"at"`
	After   string `json:"after"`
	Refused bool   `json:"refused"`
}

type Refusal struct {
	Code   string         `json:"code"`
	Params map[string]any `json:"params" apitypes:"json"`
}

type RunReview struct {
	Run        Run        `json:"run"`
	Attempt    int        `json:"attempt"`
	Asked      []Question `json:"asked" apitypes:"nonnull"`
	Unanswered bool       `json:"unanswered"`
	Viewers    bool       `json:"viewers"`
	Refusal    *Refusal   `json:"refusal"`
}

type SpacesCheck func(ctx context.Context, tx *sql.Tx, workspace, owner, conversation int64) error

func (s *Service) SetSpaces(check SpacesCheck) { s.spaces = check }

func (run runRow) continuing() bool {
	return run.State == RunRunning && run.Acceptance != "" && run.Waiting != "" && !run.waitsForLimit()
}

func (r Routine) offerEnd(finished time.Time) time.Time {
	end := finished.Add(ContinueFor)
	if r.PausedAt != nil {
		return end
	}
	if next, err := r.next(finished); err == nil && next.Before(end) {
		return next
	}
	return end
}

func (s *Service) offered(r Routine, newest Run) (*string, error) {
	if newest.State != RunFailed || !continuable(newest.ErrorCode) || newest.acceptance == "" || newest.attempt >= MaxAttempts || newest.FinishedAt == nil {
		return nil, nil
	}
	finished, err := time.Parse(timeFormat, *newest.FinishedAt)
	if err != nil {
		return nil, err
	}
	end := r.offerEnd(finished)
	if !s.clock().Before(end) {
		return nil, nil
	}
	text := end.UTC().Format(timeFormat)
	return &text, nil
}

func (s *Service) offer(r Routine, newest *Run) (err error) {
	if newest.ConversationID != nil {
		newest.ContinueUntil, err = s.offered(r, *newest)
	}
	return err
}

type continuation struct {
	run  runRow
	turn unattended.Row
}

func (s *Service) runOfRoutine(ctx context.Context, tx *sql.Tx, routine, id int64) (runRow, error) {
	run, err := scanRun(tx.QueryRowContext(ctx, `SELECT `+runColumns+` FROM routine_runs rr WHERE rr.id = ? AND rr.routine_id = ?`, id, routine))
	if errors.Is(err, sql.ErrNoRows) {
		return runRow{}, ErrNotFound
	}
	return run, err
}

func (s *Service) mayContinue(ctx context.Context, tx *sql.Tx, owner int64, r Routine, run runRow) (continuation, error) {
	c := continuation{run: run}
	if run.State == RunStarting || run.State == RunRunning {
		return c, ErrRunning
	}
	var newer bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM routine_runs WHERE routine_id = ? AND id > ?)`, r.ID, run.ID).Scan(&newer); err != nil {
		return c, err
	}
	switch {
	case run.State != RunFailed || !continuable(run.Code) || run.Acceptance == "" || !run.FinishedAt.Valid,
		newer, !s.clock().Before(r.offerEnd(run.FinishedAt.Time)):
		return c, ErrContinueOver
	case r.PausedReason == PauseAdmin:
		return c, ErrAdminPaused
	case run.Attempt >= MaxAttempts:
		return c, ErrContinueLimit
	case !r.stillAccepts(run):
		return c, ErrContinueChanged
	}
	if err := s.checkAcceptance(ctx, tx, owner, r); err != nil {
		if errors.Is(err, ErrAcceptance) || errors.Is(err, ErrModelUnknown) || errors.Is(err, ErrModelCLI) {
			return c, ErrContinueChanged
		}
		return c, err
	}
	if err := chatIsAsLeft(ctx, tx, r.WorkspaceID, owner, run); err != nil {
		return c, err
	}
	if err := s.spacesAreOpen(ctx, tx, r.WorkspaceID, owner, run); err != nil {
		return c, err
	}
	turn, found, err := unattended.ByWork(ctx, tx, run.work())
	switch {
	case err != nil:
		return c, err
	case !found:
		return c, ErrContinueOver
	case turn.State != unattended.Ended:
		return c, ErrContinueStopping
	}
	c.turn = turn
	calls, err := s.callsInWindow(ctx, tx, r.ID)
	if err != nil {
		return c, err
	}
	if calls >= MaxCallsPerDay {
		return c, ErrCallLimit
	}
	return c, nil
}

func (s *Service) spacesAreOpen(ctx context.Context, tx *sql.Tx, workspace, owner int64, run runRow) error {
	if s.spaces == nil {
		return errAgentUnavailable
	}
	err := s.spaces(ctx, tx, workspace, owner, run.Conversation.Int64)
	if _, refused := unattended.AsRefusal(err); refused {
		return ErrContinueSpace
	}
	return err
}

func chatIsAsLeft(ctx context.Context, tx *sql.Tx, workspace, owner int64, run runRow) error {
	p, err := conversations.PrivatePrincipalOf(ctx, tx, run.Conversation.Int64)
	if errors.Is(err, conversations.ErrInactive) || err == nil && (p.User != owner || p.Workspace != workspace) {
		return ErrContinueMoved
	}
	if err != nil {
		return err
	}
	var used bool
	if err := tx.QueryRowContext(ctx, `SELECT routine_interrupted = 1 FROM conversations WHERE id = ?`, run.Conversation.Int64).Scan(&used); err != nil {
		return err
	}
	if used {
		return ErrContinueMoved
	}
	return nil
}

func (s *Service) Review(ctx context.Context, workspace, owner, routine, id int64) (RunReview, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return RunReview{}, err
	}
	defer func() { _ = tx.Rollback() }()
	r, err := s.ownedRoutine(ctx, tx, workspace, owner, routine)
	if err != nil {
		return RunReview{}, err
	}
	run, err := s.runOfRoutine(ctx, tx, routine, id)
	if err != nil {
		return RunReview{}, err
	}
	out, err := s.review(ctx, tx, r, run)
	if err != nil {
		return RunReview{}, err
	}
	_, err = s.mayContinue(ctx, tx, owner, r, run)
	var refused *apierr.Error
	if errors.As(err, &refused) {
		out.Refusal = &Refusal{Code: string(refused.Code), Params: refused.Params}
		return out, nil
	}
	return out, err
}

func (s *Service) review(ctx context.Context, tx *sql.Tx, r Routine, run runRow) (RunReview, error) {
	out := RunReview{Attempt: run.Attempt}
	runs, err := s.runsOf(ctx, tx, r, MaxRuns)
	if err != nil {
		return out, err
	}
	for _, shown := range runs {
		if shown.ID == run.ID {
			out.Run = shown
		}
	}
	out.Asked = []Question{}
	if out.Run.ContinueUntil != nil || run.State == RunRunning {
		if out.Asked, out.Unanswered, err = askedBy(ctx, tx, run); err != nil {
			return out, err
		}
	}
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversation_members WHERE conversation_id = ?)`, run.Conversation).Scan(&out.Viewers)
	return out, err
}

type inSession func(ctx context.Context, tx *sql.Tx) error

func (s *Service) Continue(ctx context.Context, workspace, owner, routine, id int64, attempt int, session inSession) (Run, error) {
	if s.starter == nil || s.sch == nil {
		return Run{}, errAgentUnavailable
	}
	check := func(ctx context.Context, tx *sql.Tx) (continuation, error) {
		if err := session(ctx, tx); err != nil {
			return continuation{}, err
		}
		r, err := s.ownedRoutine(ctx, tx, workspace, owner, routine)
		if err != nil {
			return continuation{}, err
		}
		run, err := s.runOfRoutine(ctx, tx, routine, id)
		if err != nil {
			return continuation{}, err
		}
		c, err := s.mayContinue(ctx, tx, owner, r, run)
		if err == nil && run.Attempt != attempt {
			err = ErrContinueOver
		}
		return c, err
	}
	var c continuation
	err := s.tx(ctx, func(tx *sql.Tx) (err error) {
		c, err = check(ctx, tx)
		return err
	})
	if err != nil {
		return Run{}, err
	}
	sending, cancel := context.WithTimeout(context.WithoutCancel(ctx), continueLimit)
	defer cancel()
	sent := s.starter.GoOn(sending, conversations.GoOn{
		Ref:   conversations.Ref{Workspace: workspace, User: owner, Conversation: c.run.Conversation.Int64, OriginKey: originKey(id)},
		Model: agentrt.ModelRef{Provider: "cli-" + c.turn.CLI, ModelID: c.turn.Model, Account: c.turn.Account},
		Ended: c.run.Submission.Int64,
		Wait:  max(1, c.run.WaitCount),
		Guard: func(ctx context.Context, tx *sql.Tx, going string) error {
			now, err := check(ctx, tx)
			if err != nil {
				return err
			}
			return s.reopen(ctx, tx, workspace, owner, now, going)
		},
	})
	return s.continued(sending, workspace, owner, routine, id, sent)
}

func (s *Service) reopen(ctx context.Context, tx *sql.Tx, workspace, owner int64, c continuation, going string) error {
	run, now := c.run, s.stamp()
	var sending int64
	if err := tx.QueryRowContext(ctx, `UPDATE routine_runs SET state = 'running', waiting = ?1, wait_reason = '', wait_until = NULL, worked_ms = 0, resumed_at = ?2, sendings = sendings + 1,
		continued = json_insert(continued, '$[#]', json_object('at', ?2, 'after', error_code)), error_code = '', error_reason = '' WHERE id = ?3 RETURNING sendings`, going, now, run.ID).Scan(&sending); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE conversations SET cli_permissions = 'ask' WHERE id = ? AND cli_permissions <> 'ask'`, run.Conversation.Int64); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM routine_agent_calls WHERE run_id = ?`, run.ID); err != nil {
		return err
	}
	if err := s.reserveCall(ctx, tx, run.Routine, run.ID); err != nil {
		return err
	}
	wait := c.turn.Work
	wait.Item = run.pause().Item
	if err := unattended.WaitAgain(ctx, tx, wait, c.turn.Identity, s.clock()); err != nil {
		return err
	}
	if _, err := s.sch.Reschedule(ctx, tx, s.finishJob(run.ID, owner, workspace, s.clock().Add(pollEvery))); err != nil {
		return err
	}
	return audit.Record(ctx, tx, audit.Event{Workspace: workspace, Actor: owner, Action: audit.RoutineRunContinued, TargetType: audit.TargetRoutine, Target: run.Routine,
		Details: audit.Details{"run": run.ID, "sending": sending}})
}

func (s *Service) continued(ctx context.Context, workspace, owner, routine, id int64, sent error) (Run, error) {
	var out Run
	err := s.tx(ctx, func(tx *sql.Tx) error {
		r, err := s.ownedRoutine(ctx, tx, workspace, owner, routine)
		if err != nil {
			return err
		}
		run, err := s.runOfRoutine(ctx, tx, routine, id)
		if err != nil {
			return err
		}
		if sent != nil && run.continuing() {
			if err := s.settleSending(ctx, tx, run, true); err != nil {
				return err
			}
		}
		review, err := s.review(ctx, tx, r, run)
		out = review.Run
		return err
	})
	switch {
	case err != nil || sent == nil:
		return out, err
	case out.State == RunRunning && !refusedToContinue(sent):
		slog.Warn("routines: whether a run goes on is not known yet", "run", id, "err", sent)
		return out, nil
	}
	return Run{}, whyNotContinued(id, sent)
}

func refusedToContinue(err error) bool {
	var refused *apierr.Error
	return errors.As(err, &refused)
}

func whyNotContinued(run int64, err error) error {
	var status *agentrt.StatusError
	switch {
	case refusedToContinue(err):
		return err
	case errors.Is(err, conversations.ErrInactive), errors.Is(err, conversations.ErrGone), errors.Is(err, conversations.ErrNotFound):
		return ErrContinueMoved
	case errors.As(err, &status) && status.Reason == "busy":
		return ErrContinueStopping
	}
	slog.Warn("routines: a run could not be continued", "run", run, "err", err)
	return errAgentUnavailable
}

func (s *Service) settleSending(ctx context.Context, tx *sql.Tx, run runRow, clicking bool) error {
	sending, err := conversations.GoingOn(ctx, tx, run.Conversation.Int64, run.Waiting)
	switch {
	case err != nil || sending == conversations.SendingUnsettled:
		return err
	case sending == conversations.SendingRefused:
		return s.putBack(ctx, tx, run, clicking)
	}
	return s.close(ctx, tx, run.ID, run.Routine, RunFailed, string(apierr.CodeRoutineEffectsUnknown))
}

func (s *Service) putBack(ctx context.Context, tx *sql.Tx, run runRow, clicking bool) error {
	if _, err := tx.ExecContext(ctx, `UPDATE routine_runs SET state = 'failed', waiting = '', error_code = json_extract(continued, '$[#-1].after'), error_reason = '',
		continued = CASE WHEN ? THEN json_remove(continued, '$[#-1]') ELSE json_set(continued, '$[#-1].refused', json('true')) END
		WHERE id = ? AND state = 'running' AND waiting = ?`, clicking, run.ID, run.Waiting); err != nil {
		return err
	}
	return unattended.StopItems(ctx, tx, run.first(), string(apierr.CodeRoutineRunOver))
}

func (s *Service) followContinue(ctx context.Context, job schedule.Job, run runRow) error {
	return s.claimed(ctx, job, func(tx *sql.Tx) error {
		now, found, err := runningRun(ctx, tx, run)
		if err != nil || !found {
			return err
		}
		if now.continuing() {
			if err := s.settleSending(ctx, tx, now, false); err != nil {
				return err
			}
			if now, found, err = runningRun(ctx, tx, run); err != nil || !found {
				return err
			}
		}
		return s.poll(ctx, tx, job, now)
	})
}

func runID(req *http.Request) (routine, run int64, ok bool) {
	routine, ok = routineID(req)
	run, err := strconv.ParseInt(req.PathValue("run"), 10, 64)
	return routine, run, ok && err == nil && run > 0
}

func (s *Service) handleReview(w http.ResponseWriter, req *http.Request) {
	owner, workspace := caller(req)
	routine, run, ok := runID(req)
	if !ok {
		fail(w, req, ErrNotFound)
		return
	}
	review, err := s.Review(req.Context(), workspace, owner, routine, run)
	if err != nil {
		fail(w, req, err)
		return
	}
	writeJSON(w, http.StatusOK, review)
}

func (s *Service) handleContinue(accounts *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		owner, workspace := caller(req)
		routine, id, ok := runID(req)
		if !ok {
			fail(w, req, ErrNotFound)
			return
		}
		if err := s.Owns(req.Context(), workspace, owner, routine); err != nil {
			fail(w, req, err)
			return
		}
		var body struct {
			Attempt int `json:"if_attempt"`
		}
		if !readJSON(w, req, &body) {
			return
		}
		run, err := s.Continue(req.Context(), workspace, owner, routine, id, body.Attempt, func(ctx context.Context, tx *sql.Tx) error {
			if _, err := accounts.SessionSignIn(ctx, tx, req, owner); err != nil {
				return fmt.Errorf("%w: %w", ErrNotFound, err)
			}
			return nil
		})
		if err != nil {
			fail(w, req, err)
			return
		}
		writeJSON(w, http.StatusAccepted, run)
	}
}
