package routines

import (
	"context"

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
