package nodes

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"taskto.ai/taskto/internal/schedule"
)

const KindSweepPairings schedule.Kind = "node.pairing-sweep"

const sweepKey = "pairings"

func (s *Service) Attach(sch *schedule.Service) error {
	if err := sch.RegisterReserved(KindSweepPairings, s.sweepJob); err != nil {
		return err
	}
	if err := sch.RegisterReserved(KindWake, s.wakeJob); err != nil {
		return err
	}
	if err := sch.RegisterReserved(KindWaitExpire, s.waitExpireJob); err != nil {
		return err
	}
	if err := sch.RegisterReserved(KindJobCheck, s.jobCheckJob); err != nil {
		return err
	}
	s.sched = sch
	return nil
}

func (s *Service) sweepJob(ctx context.Context, j schedule.Job) error {
	err := s.write(ctx, func(tx *sql.Tx) error {
		if err := s.sched.Claim(ctx, tx, j); err != nil {
			return err
		}
		now := s.now().UnixMilli()
		if _, err := tx.ExecContext(ctx, `DELETE FROM node_pairings WHERE user_id=? AND expires_at<=?`, j.UserID, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM nodes WHERE user_id=? AND confirmed_at IS NULL AND expires_at<=?`, j.UserID, now); err != nil {
			return err
		}
		return s.arm(ctx, tx, j.UserID, j.WorkspaceID)
	})
	if errors.Is(err, schedule.ErrClaimLost) {
		return nil
	}
	return err
}

func (s *Service) arm(ctx context.Context, tx *sql.Tx, user, workspace int64) error {
	if s.sched == nil {
		return nil
	}
	var last sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT max(e) FROM (SELECT expires_at e FROM node_pairings WHERE user_id=? UNION ALL SELECT expires_at FROM nodes WHERE user_id=? AND confirmed_at IS NULL)`, user, user).Scan(&last); err != nil {
		return err
	}
	if !last.Valid {
		return nil
	}
	if workspace == 0 {
		err := tx.QueryRowContext(ctx, `SELECT m.workspace_id FROM memberships m WHERE m.user_id=? ORDER BY m.workspace_id LIMIT 1`, user).Scan(&workspace)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	_, err := s.sched.Reschedule(ctx, tx, schedule.Job{Kind: KindSweepPairings, UserID: user, WorkspaceID: workspace, DedupeKey: sweepKey, RunAt: time.UnixMilli(last.Int64).UTC()})
	if errors.Is(err, schedule.ErrTooMany) {
		slog.Warn("nodes: the pairing sweep could not be queued", "err", err)
		return nil
	}
	return err
}

func (s *Service) Reconcile(ctx context.Context) error {
	if s.sched == nil {
		return nil
	}
	if err := s.reconcileWaits(ctx); err != nil {
		return err
	}
	if err := s.reconcileJobs(ctx); err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT user_id FROM (SELECT user_id FROM node_pairings UNION ALL SELECT user_id FROM nodes WHERE confirmed_at IS NULL) r
		WHERE NOT EXISTS (SELECT 1 FROM scheduled_jobs j WHERE j.user_id=r.user_id AND j.kind=? AND j.dedupe_key=? AND j.state IN ('pending','running'))`,
		string(KindSweepPairings), sweepKey)
	if err != nil {
		return err
	}
	var users []int64
	for rows.Next() {
		var user int64
		if err := rows.Scan(&user); err != nil {
			_ = rows.Close()
			return err
		}
		users = append(users, user)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, user := range users {
		if err := s.reconcileUser(ctx, user); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) reconcileUser(ctx context.Context, user int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		switch live, err := s.sched.Find(ctx, tx, user, KindSweepPairings, sweepKey); {
		case err == nil && (live.State == schedule.StatePending || live.State == schedule.StateRunning):
			return nil
		case err != nil && !errors.Is(err, schedule.ErrNotFound):
			return err
		}
		return s.arm(ctx, tx, user, 0)
	})
}
