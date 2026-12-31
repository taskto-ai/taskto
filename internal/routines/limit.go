package routines

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/schedule"
	"taskto.ai/taskto/internal/unattended"
)

const (
	WaitLimit = "limit"

	limitLateness = 24 * time.Hour
	limitUnknown  = time.Hour
)

type LimitCheck func(ctx context.Context, tx *sql.Tx, user int64, account, model string, now time.Time) (limited bool, until time.Time, err error)

func (s *Service) SetLimits(check LimitCheck) { s.limits = check }

func attemptItem(run int64, attempt int) string {
	item := strconv.FormatInt(run, 10)
	if attempt > 1 {
		item += ":" + strconv.Itoa(attempt)
	}
	return item
}

func waitItem(run int64, attempt int) string {
	return fmt.Sprintf("%d:w%d", run, attempt)
}

func runOf(item string) string {
	run, _, _ := strings.Cut(item, ":")
	return run
}

func (run runRow) pause() unattended.Work {
	return unattended.Work{Kind: turnKind, Item: waitItem(run.ID, run.Attempt)}
}

func (run runRow) waitsForLimit() bool { return run.WaitReason == WaitLimit }

func (run runRow) limitCode() string {
	if run.WaitCount > 0 {
		return string(apierr.CodeRoutineLimitWaitEnded)
	}
	return string(apierr.CodeRoutineLimitReached)
}

func (s *Service) limitReached(ctx context.Context, tx *sql.Tx, job schedule.Job, run runRow) error {
	turn, found, err := unattended.ByWork(ctx, tx, run.work())
	if err != nil {
		return err
	}
	if found && turn.State != unattended.Ended {
		if s.withinLimit(run) != nil {
			return s.close(ctx, tx, run.ID, run.Routine, RunFailed, string(apierr.CodeRoutineEffectsUnknown))
		}
		return s.poll(ctx, tx, job, run)
	}
	if run.waits() {
		run.StartedAt = s.clock().Add(-run.Worked)
	}
	may := false
	if found && s.withinLimit(run) == nil {
		if may, err = s.mayWait(ctx, tx, run); err != nil {
			return err
		}
	}
	if !may || run.WaitCount >= conversations.MaxLimitWaits || run.Attempt >= MaxAttempts {
		return s.close(ctx, tx, run.ID, run.Routine, RunFailed, run.limitCode())
	}
	_, until, err := s.limitUntil(ctx, tx, turn)
	if err != nil {
		return err
	}
	wait := turn.Work
	wait.Item = run.pause().Item
	if err := unattended.Wait(ctx, tx, wait, turn.Identity, s.clock()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE routine_runs SET wait_reason = ?, wait_until = ?, worked_ms = ?, wait_count = wait_count + 1 WHERE id = ?`,
		WaitLimit, until.UTC().Format(timeFormat), max(0, s.clock().Sub(run.StartedAt)).Milliseconds(), run.ID); err != nil {
		return err
	}
	return s.poll(ctx, tx, job, run)
}

func (s *Service) limitUntil(ctx context.Context, tx *sql.Tx, turn unattended.Row) (limited bool, until time.Time, err error) {
	now := s.clock()
	limited, until, err = s.limits(ctx, tx, turn.User, turn.Account, turn.Model, now)
	if !limited || !until.After(now) {
		return limited, now.Add(limitUnknown), err
	}
	return true, until, err
}

func (s *Service) mayWait(ctx context.Context, tx *sql.Tx, run runRow) (bool, error) {
	if s.limits == nil {
		return false, nil
	}
	var owner int64
	err := tx.QueryRowContext(ctx, `SELECT r.owner_id FROM routine_runs rr JOIN routines r ON r.id = rr.routine_id
		JOIN conversations c ON c.id = rr.conversation_id AND c.owner_id = r.owner_id AND c.workspace_id = r.workspace_id
		WHERE rr.id = ? AND r.paused_at IS NULL AND c.routine_interrupted = 0`, run.ID).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, err = conversations.PrivatePrincipalOf(ctx, tx, run.Conversation.Int64)
	if errors.Is(err, conversations.ErrInactive) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return conversations.WaitEnabled(ctx, tx, owner)
}

func (s *Service) limitEnded(ctx context.Context, tx *sql.Tx, job schedule.Job, run runRow) (string, error) {
	if code, err := s.withdrawnCode(ctx, tx, job, run, conversations.Outcome{}); err != nil || code != "" {
		return code, err
	}
	wait, found, err := unattended.ByWork(ctx, tx, run.pause())
	if err != nil {
		return "", err
	}
	if code, known := stopCode(wait.StopReason); known {
		return code, nil
	}
	may, err := s.mayWait(ctx, tx, run)
	if err != nil {
		return "", err
	}
	late := !run.WaitUntil.Valid || s.clock().After(run.WaitUntil.Time.Add(limitLateness))
	if !found || wait.State == unattended.Ended || !may || late {
		return string(apierr.CodeRoutineLimitWaitEnded), nil
	}
	return "", nil
}

func (s *Service) followLimit(ctx context.Context, job schedule.Job, run runRow) error {
	due := false
	var turn unattended.Row
	err := s.claimed(ctx, job, func(tx *sql.Tx) error {
		now, found, err := runningRun(ctx, tx, run)
		if err != nil || !found {
			return err
		}
		if !now.waitsForLimit() {
			return s.poll(ctx, tx, job, now)
		}
		if now.Waiting != "" {
			return s.followSent(ctx, tx, job, now)
		}
		code, err := s.limitEnded(ctx, tx, job, now)
		if err != nil {
			return err
		}
		if code != "" {
			return s.close(ctx, tx, now.ID, now.Routine, RunFailed, code)
		}
		if s.clock().Before(now.WaitUntil.Time) {
			return s.poll(ctx, tx, job, now)
		}
		if turn, found, err = unattended.ByWork(ctx, tx, now.work()); err != nil {
			return err
		}
		if !found {
			return s.close(ctx, tx, now.ID, now.Routine, RunFailed, now.limitCode())
		}
		limited, until, err := s.limitUntil(ctx, tx, turn)
		if err != nil {
			return err
		}
		if limited {
			return s.waitAgain(ctx, tx, job, now, until)
		}
		run, due = now, true
		return nil
	})
	if err != nil || !due {
		return err
	}
	return s.goOn(ctx, job, run, turn)
}

func (s *Service) followSent(ctx context.Context, tx *sql.Tx, job schedule.Job, run runRow) error {
	sent, err := conversations.GoingOn(ctx, tx, run.Conversation.Int64, run.Waiting)
	switch {
	case err != nil:
		return err
	case sent == conversations.SendingUnsettled:
		return s.poll(ctx, tx, job, run)
	case sent == conversations.SendingRefused:
		return s.waitAgain(ctx, tx, job, run, run.WaitUntil.Time)
	}
	return s.close(ctx, tx, run.ID, run.Routine, RunFailed, string(apierr.CodeRoutineEffectsUnknown))
}

func (s *Service) waitAgain(ctx context.Context, tx *sql.Tx, job schedule.Job, run runRow, until time.Time) error {
	if run.WaitCount >= conversations.MaxLimitWaits {
		return s.close(ctx, tx, run.ID, run.Routine, RunFailed, run.limitCode())
	}
	if _, err := tx.ExecContext(ctx, `UPDATE routine_runs SET waiting = '', wait_until = ?, wait_count = wait_count + 1 WHERE id = ?`, until.UTC().Format(timeFormat), run.ID); err != nil {
		return err
	}
	return s.poll(ctx, tx, job, run)
}

var errWaitMoved = errors.New("the wait for the usage limit changed before the run could go on")

func (s *Service) goOn(ctx context.Context, job schedule.Job, run runRow, turn unattended.Row) error {
	if s.starter == nil {
		return s.again(ctx, job, run)
	}
	err := s.starter.GoOn(ctx, conversations.GoOn{
		Ref:   s.ref(job, run),
		Model: agentrt.ModelRef{Provider: "cli-" + turn.CLI, ModelID: turn.Model, Account: turn.Account},
		Turn:  strings.TrimPrefix(turn.Turn, fmt.Sprintf("c%d-", turn.Conversation)),
		Wait:  run.WaitCount,
		Fresh: !run.Sent,
		Guard: func(ctx context.Context, tx *sql.Tx, attempt string) error {
			return s.sendsOn(ctx, tx, job, run, turn, attempt)
		},
	})
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, conversations.ErrInactive), errors.Is(err, conversations.ErrGone), errors.Is(err, conversations.ErrNotFound):
		return s.claimed(ctx, job, func(tx *sql.Tx) error {
			now, found, err := runningRun(ctx, tx, run)
			if err != nil || !found {
				return err
			}
			return s.close(ctx, tx, now.ID, now.Routine, RunFailed, now.limitCode())
		})
	case err != nil && !errors.Is(err, errWaitMoved) && !errors.Is(err, schedule.ErrClaimLost):
		slog.Warn("routines: a run could not go on after its usage limit; trying again", "run", run.ID, "err", err)
	}
	return s.again(ctx, job, run)
}

func (s *Service) sendsOn(ctx context.Context, tx *sql.Tx, job schedule.Job, run runRow, turn unattended.Row, attempt string) error {
	if err := s.sch.Claim(ctx, tx, job); err != nil {
		return err
	}
	now, found, err := runningRun(ctx, tx, run)
	if err != nil {
		return err
	}
	if !found || !now.waitsForLimit() || now.Waiting != "" || now.Submission != run.Submission || now.WaitCount != run.WaitCount {
		return errWaitMoved
	}
	code, err := s.limitEnded(ctx, tx, job, now)
	if err != nil {
		return err
	}
	if code != "" {
		return errWaitMoved
	}
	limited, _, err := s.limitUntil(ctx, tx, turn)
	if err != nil {
		return err
	}
	if limited {
		return errWaitMoved
	}
	_, err = tx.ExecContext(ctx, `UPDATE routine_runs SET waiting = ? WHERE id = ?`, attempt, run.ID)
	return err
}
