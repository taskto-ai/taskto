package routines

import (
	"context"
	"time"

	"taskto.ai/taskto/internal/suspension"
	"taskto.ai/taskto/internal/waiting"
)

func (s *Service) WaitingSource() waiting.Source {
	return waiting.Source{Kind: waiting.KindRoutineAcceptance, Read: s.waitingAcceptances}
}

func (r Routine) needsAcceptance() bool {
	return r.AcceptedAt == nil && (r.Model.Account != "" || r.proposed()) && !r.Ended && r.PausedReason != PauseAdmin
}

func (s *Service) waitingAcceptances(ctx context.Context, workspace, user int64) (waiting.List, error) {
	if suspended, err := suspension.Is(ctx, s.db, workspace); err != nil || suspended {
		return waiting.List{}, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+columns+` FROM routines WHERE `+mine+` AND routines.accepted_at IS NULL ORDER BY routines.id`, workspace, user)
	if err != nil {
		return waiting.List{}, err
	}
	defer rows.Close()
	var out waiting.List
	for rows.Next() {
		r, err := s.scan(rows)
		if err != nil {
			return waiting.List{}, err
		}
		if !r.needsAcceptance() {
			continue
		}
		since, err := time.Parse(timeFormat, r.UpdatedAt)
		if err != nil {
			return waiting.List{}, err
		}
		out.Items = append(out.Items, waiting.Item{ID: waiting.ItemID(waiting.KindRoutineAcceptance, r.ID), Kind: waiting.KindRoutineAcceptance,
			Title: r.Title, Count: 1, Since: &since, Target: waiting.Routine(r.ID)})
	}
	return out, rows.Err()
}
