package routines

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/unattended"
)

const (
	WaitApproval = "approval"

	waitReadLimit = 10 * time.Second
	waitGrace     = time.Minute
)

type Wait struct {
	Since  *time.Time
	Until  *time.Time
	Waited time.Duration

	Expired bool
	Asked   []Question
}

type Waits interface {
	RoutineWait(ctx context.Context, user int64, turn string) (Wait, error)
}

func (s *Service) SetWaits(w Waits) { s.waits = w }

func (run runRow) waits() bool { return run.WaitReason != "" }

func (run runRow) waitExpired(now time.Time) bool {
	return run.WaitReason == WaitApproval && run.WaitUntil.Valid && !now.Before(run.WaitUntil.Time.Add(waitGrace))
}

func (t turns) FollowWait(ctx context.Context, w unattended.Work) error {
	id, err := strconv.ParseInt(runOf(w.Item), 10, 64)
	if err != nil {
		return err
	}
	run, found, err := t.s.loadRun(ctx, w.Workspace, w.User, id)
	if err == nil && found && run.work().Item == w.Item {
		_, err = t.s.readWait(ctx, w.User, run)
	}
	return err
}

func (s *Service) readWait(ctx context.Context, user int64, run runRow) (runRow, error) {
	if s.waits == nil || run.Acceptance == "" || run.State != RunRunning || run.waitsForLimit() {
		return run, nil
	}
	turn, found, err := unattended.ByWork(ctx, s.db, run.work())
	if err != nil || !found || !turn.MayHaveRun() {
		return run, err
	}
	order := &s.waiting[run.ID%int64(len(s.waiting))]
	order.Lock()
	defer order.Unlock()
	reading, cancel := context.WithTimeout(ctx, waitReadLimit)
	defer cancel()
	now, err := s.waits.RoutineWait(reading, user, turn.Turn)
	if err != nil {
		return run, err
	}
	err = s.tx(ctx, func(tx *sql.Tx) error { return s.saveWait(ctx, tx, run, now) })
	if err != nil {
		return run, err
	}
	fresh, err := scanRun(s.db.QueryRowContext(ctx, `SELECT `+runColumns+` FROM routine_runs rr WHERE rr.id = ?`, run.ID))
	if errors.Is(err, sql.ErrNoRows) {
		return run, nil
	}
	return fresh, err
}

func (s *Service) saveWait(ctx context.Context, tx *sql.Tx, run runRow, now Wait) error {
	var text string
	err := tx.QueryRowContext(ctx, `SELECT coalesce(attempt_from, started_at) FROM routine_runs WHERE id = ? AND state = 'running' AND attempt = ? AND wait_reason <> 'limit'`, run.ID, run.Attempt).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(now.Asked) > 0 || !now.Expired {
		if err := saveAsked(ctx, tx, run, now.Asked); err != nil {
			return err
		}
	}
	if now.Expired {
		if _, err := tx.ExecContext(ctx, `UPDATE routine_runs SET error_code = ? WHERE id = ? AND state = 'running' AND error_code = ''`,
			string(apierr.CodeRoutineApprovalExpired), run.ID); err != nil {
			return err
		}
		return unattended.Stop(ctx, tx, run.work(), string(apierr.CodeRoutineApprovalExpired))
	}
	started, err := time.Parse(timeFormat, text)
	if err != nil {
		return err
	}
	resumed := started.Add(max(0, now.Waited)).UTC()
	reason, worked := "", int64(0)
	var until any
	if now.Since != nil && now.Until != nil {
		reason, until = WaitApproval, now.Until.UTC().Format(timeFormat)
		worked = max(0, now.Since.Sub(resumed)).Milliseconds()
	}
	_, err = tx.ExecContext(ctx, `UPDATE routine_runs SET wait_reason = ?1, wait_until = ?2, worked_ms = ?3, resumed_at = ?4
		WHERE id = ?5 AND (wait_reason <> ?1 OR wait_until IS NOT ?2 OR worked_ms <> ?3 OR coalesce(resumed_at, started_at) <> ?4)`,
		reason, until, worked, resumed.Format(timeFormat), run.ID)
	return err
}

func expiredApproval(code string) bool {
	return apierr.Code(code) == apierr.CodeRoutineApprovalExpired
}
