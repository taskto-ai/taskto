package apps

import (
	"context"
	"database/sql"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/quota"
	"taskto.ai/taskto/internal/recordstore"
)

type heldQuota struct{ held []*quota.Reservation }

func (h *heldQuota) release() {
	for _, r := range h.held {
		r.Release()
	}
}

func (s *Service) keep(tx *sql.Tx, r *quota.Reservation) {
	if r == nil {
		return
	}
	if h, ok := s.holds.Load(tx); ok {
		h.(*heldQuota).held = append(h.(*heldQuota).held, r)
		return
	}
	r.Release()
}

func (s *Service) HoldQuota(tx *sql.Tx) (commit func() error, done func()) {
	held := &heldQuota{}
	s.holds.Store(tx, held)
	return func() error { return s.quota.Commit(tx, held.held) }, func() {
		s.holds.Delete(tx)
		held.release()
	}
}

func (s *Service) records(ctx context.Context, tx *sql.Tx, appID int64) (recordstore.AppRecords, error) {
	var sp access.Space
	if err := tx.QueryRowContext(ctx, `SELECT s.id, s.workspace_id FROM apps a JOIN spaces s ON s.id = a.space_id WHERE a.id = ?`, appID).
		Scan(&sp.ID, &sp.WorkspaceID); err != nil {
		return recordstore.AppRecords{}, err
	}
	return recordstore.OpenApp(ctx, tx, appID, func(n int) error {
		r, err := s.reserveQuota(ctx, tx, sp, int64(n))
		s.keep(tx, r)
		return err
	})
}

func byPerson(at string, a Actor, action string) recordstore.AppWrite {
	return recordstore.AppWrite{At: at, By: a.UserID, Agent: a.Agent, Token: a.Via, Action: action}
}

func bySystem(at string, a SystemActor, action string) recordstore.AppWrite {
	w := recordstore.AppWrite{At: at, Action: action}
	switch a.Kind {
	case SystemKindIntegration:
		w.Integration = a.ID
	case SystemKindAgent:
		w.Effect = a.ID
	case SystemKindPublication:
		w.Publication = a.ID
	}
	return w
}

func declareRecords(ctx context.Context, tx *sql.Tx, appID int64, def Definition, by int64) error {
	return recordstore.DeclareApp(ctx, tx, appID, def.Collection.Declaration(), by)
}
