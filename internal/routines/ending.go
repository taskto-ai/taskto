package routines

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/schedule"
	"taskto.ai/taskto/internal/unattended"
)

func (s *Service) decide(ctx context.Context, job schedule.Job, run runRow, out conversations.Outcome) error {
	if out.Limit != nil && out.Limit.User == job.UserID && out.Limit.Workspace == job.WorkspaceID && out.Limit.Submission == run.Submission.Int64 && out.Limit.Conversation == run.Conversation.Int64 {
		err := s.decideOnce(ctx, job, run, out)
		if !errors.Is(err, conversations.ErrInactive) && !errors.Is(err, schedule.ErrTooMany) {
			return err
		}
	}
	out.Limit = nil
	return s.decideOnce(ctx, job, run, out)
}

func (s *Service) decideOnce(ctx context.Context, job schedule.Job, run runRow, out conversations.Outcome) error {
	cut := false
	err := s.claimed(ctx, job, func(tx *sql.Tx) error {
		now, found, err := runningRun(ctx, tx, run)
		if err != nil || !found {
			return err
		}
		if now.Submission != run.Submission || now.Waiting != "" || now.waitsForLimit() {
			return s.poll(ctx, tx, job, now)
		}
		if out.Succeeded() && now.Acceptance != "" {
			if sent, err := attemptSent(ctx, tx, now); err != nil {
				return err
			} else if !sent {
				out.Result = conversations.TurnFailed
			}
		}
		code, err := s.endCode(ctx, tx, job, now, out)
		switch {
		case err != nil:
			return err
		case !out.Settled && code == "":
			return s.poll(ctx, tx, job, now)
		case !out.Settled:
			cut = true
			return cutIn(ctx, tx, now, code)
		case code == "" && out.Succeeded():
			return s.close(ctx, tx, now.ID, now.Routine, RunDone, "")
		case code == "" && out.Limit != nil:
			if err := out.Limit.ScheduleRoutine(ctx, tx, s.sch, now.ID, now.WaitCount); err != nil {
				return err
			}
			return s.poll(ctx, tx, job, now)
		case code == "" && now.Acceptance != "" && out.Result == conversations.TurnLimit:
			return s.limitReached(ctx, tx, job, now)
		case code == "":
			code = resultCode(now, out.Result)
		}
		return s.close(ctx, tx, now.ID, now.Routine, RunFailed, code)
	})
	if err != nil || !cut {
		return err
	}
	return s.stopCut(ctx, job, run)
}

func attemptSent(ctx context.Context, tx *sql.Tx, run runRow) (bool, error) {
	if run.Attempt < 2 || !run.Sent {
		return run.Sent, nil
	}
	turn, _, err := unattended.ByWork(ctx, tx, run.work())
	return turn.MayHaveRun(), err
}

func (s *Service) stopCut(ctx context.Context, job schedule.Job, run runRow) error {
	if err := s.stop(ctx, job, run); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		slog.Warn("routines: a run cut short could not be stopped; trying again", "run", run.ID, "err", err)
		return s.again(ctx, job, run)
	}
	return s.claimed(ctx, job, func(tx *sql.Tx) error {
		now, found, err := runningRun(ctx, tx, run)
		if err != nil || !found {
			return err
		}
		code, err := s.endCode(ctx, tx, job, now, conversations.Outcome{})
		if err != nil {
			return err
		}
		return s.close(ctx, tx, now.ID, now.Routine, RunFailed, code)
	})
}

func runningRun(ctx context.Context, tx *sql.Tx, run runRow) (runRow, bool, error) {
	now, err := scanRun(tx.QueryRowContext(ctx, `SELECT `+runColumns+` FROM routine_runs rr WHERE rr.id = ? AND rr.routine_id = ? AND rr.state = 'running'`, run.ID, run.Routine))
	if errors.Is(err, sql.ErrNoRows) {
		return runRow{}, false, nil
	}
	return now, err == nil, err
}

func cutIn(ctx context.Context, tx *sql.Tx, run runRow, ended string) error {
	code, reason, _ := strings.Cut(ended, reasonSeparator)
	if _, err := tx.ExecContext(ctx, `UPDATE routine_runs SET error_code = ?, error_reason = ? WHERE id = ?`, code, reason, run.ID); err != nil {
		return err
	}
	return unattended.StopItems(ctx, tx, run.first(), ended)
}

func (s *Service) endCode(ctx context.Context, tx *sql.Tx, job schedule.Job, run runRow, out conversations.Outcome) (string, error) {
	turn, _, err := unattended.ByWork(ctx, tx, run.work())
	if err != nil {
		return "", err
	}
	code, err := s.withdrawnCode(ctx, tx, job, run, out)
	if err != nil {
		return "", err
	}
	expired := run.waitExpired(s.clock())
	overdue := !out.Settled && (expired || s.withinLimit(run) != nil)
	if code == "" && (overdue || out.Settled && !out.Succeeded()) {
		code, _ = stopCode(turn.StopReason)
		if run.Continued > 0 && turn.StopReason == unattended.ReasonSessionLost {
			code = string(apierr.CodeRoutineSessionLost)
		}
	}
	switch {
	case code != "" || !overdue:
	case expired:
		code = string(apierr.CodeRoutineApprovalExpired)
	default:
		code = string(apierr.CodeRoutineTimedOut)
	}
	lost := out.Result == conversations.TurnEffectsUnknown || run.Sent && turn.StopReason == unattended.ReasonUnknown
	if lost && (code != "" || out.Settled) {
		return string(apierr.CodeRoutineEffectsUnknown), nil
	}
	return code, nil
}

func (s *Service) withdrawnCode(ctx context.Context, tx *sql.Tx, job schedule.Job, run runRow, out conversations.Outcome) (string, error) {
	if cutShort(run.Code) && (!out.Succeeded() || run.Code != string(apierr.CodeRoutineAdminPaused)) {
		return withReason(run.Code, run.Reason), nil
	}
	if run.Acceptance == "" {
		return "", nil
	}
	r, err := s.ownedRoutine(ctx, tx, job.WorkspaceID, job.UserID, run.Routine)
	switch {
	case err != nil:
		return "", err
	case !r.stillAccepts(run):
		err = ErrAcceptance
	case out.Succeeded():
		return "", nil
	case r.PausedReason == PauseAdmin:
		err = ErrAdminPaused
	default:
		err = s.checkAcceptance(ctx, tx, job.UserID, r)
	}
	if code, ended := endedCode(err); ended {
		return code, nil
	}
	return "", err
}

func resultCode(run runRow, result conversations.TurnResult) string {
	switch {
	case result == conversations.TurnStopped:
		return string(apierr.CodeRoutineStopped)
	case result == conversations.TurnApprovalExpired && run.Acceptance != "":
		return string(apierr.CodeRoutineApprovalExpired)
	}
	return string(apierr.CodeRoutineRunFailed)
}
