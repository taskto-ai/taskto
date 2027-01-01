package routines

import (
	"context"
	"database/sql"
	"errors"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/suspension"
	"taskto.ai/taskto/internal/waiting"
)

func (s *Service) WaitingSource() waiting.Source {
	return waiting.Source{Kind: waiting.KindRoutineAcceptance, Read: s.waitingAcceptances}
}

func (r Routine) needsAcceptance() bool {
	return r.AcceptedAt == nil && (r.Model.Account != "" || r.proposed()) && !r.Ended && r.PausedReason != PauseAdmin
}

type withSince struct {
	row   scanner
	since *int64
}

func (w withSince) Scan(into ...any) error { return w.row.Scan(append(into, w.since)...) }

func (s *Service) waitingAcceptances(ctx context.Context, workspace, user int64) (waiting.List, error) {
	if suspended, err := suspension.Is(ctx, s.db, workspace); err != nil || suspended {
		return waiting.List{}, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+columns+`, coalesce(routines.unaccepted_since, 0) FROM routines WHERE `+mine+` AND routines.accepted_at IS NULL ORDER BY routines.id`, workspace, user)
	if err != nil {
		return waiting.List{}, err
	}
	defer rows.Close()
	var out waiting.List
	for rows.Next() {
		var since int64
		r, err := s.scan(withSince{rows, &since})
		if err != nil {
			return waiting.List{}, err
		}
		if !r.needsAcceptance() {
			continue
		}
		out.Items = append(out.Items, waiting.Item{ID: waiting.ItemID(waiting.KindRoutineAcceptance, r.ID), Kind: waiting.KindRoutineAcceptance,
			Title: r.Title, Count: 1, Since: waiting.Milliseconds(since), Target: waiting.Routine(r.ID)})
	}
	return out, rows.Err()
}

func (s *Service) ContinueSource() waiting.Source {
	return waiting.Source{Kind: waiting.KindRoutineContinue, Read: s.waitingContinuations}
}

func (s *Service) waitingContinuations(ctx context.Context, workspace, user int64) (waiting.List, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return waiting.List{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if suspended, err := suspension.Is(ctx, tx, workspace); err != nil || suspended {
		return waiting.List{}, err
	}
	runs, err := endedRuns(ctx, tx, workspace, user)
	if err != nil {
		return waiting.List{}, err
	}
	var out waiting.List
	for _, run := range runs {
		r, err := s.ownedRoutine(ctx, tx, workspace, user, run.Routine)
		if err != nil {
			return waiting.List{}, err
		}
		_, err = s.mayContinue(ctx, tx, user, r, run)
		var refused *apierr.Error
		if errors.As(err, &refused) {
			continue
		}
		if err != nil {
			return waiting.List{}, err
		}
		until := r.offerEnd(run.FinishedAt.Time)
		out.Items = append(out.Items, waiting.Item{ID: waiting.ItemID(waiting.KindRoutineContinue, r.ID), Kind: waiting.KindRoutineContinue,
			Title: r.Title, Count: 1, Since: &run.FinishedAt.Time, Until: &until, Target: waiting.Routine(r.ID)})
	}
	return out, nil
}

func endedRuns(ctx context.Context, tx *sql.Tx, workspace, user int64) ([]runRow, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+runColumns+` FROM routines JOIN routine_runs rr ON rr.id = (SELECT max(id) FROM routine_runs WHERE routine_id = routines.id)
		WHERE `+mine+` AND rr.state = 'failed' AND rr.error_code IN (?, ?) ORDER BY routines.id`,
		workspace, user, string(apierr.CodeRoutineApprovalExpired), string(apierr.CodeRoutineEffectsUnknown))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []runRow
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, run)
	}
	return out, rows.Err()
}
