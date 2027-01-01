package routines

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"taskto.ai/taskto/internal/apierr"
)

type Question struct {
	Tool     string `json:"tool"`
	Kind     string `json:"kind"`
	Input    string `json:"input"`
	InputCut bool   `json:"input_cut"`
}

type askedIn struct {
	Attempt    int        `json:"attempt"`
	Unanswered bool       `json:"unanswered"`
	Questions  []Question `json:"questions"`
}

func continuable(code string) bool {
	return expiredApproval(code) || apierr.Code(code) == apierr.CodeRoutineEffectsUnknown
}

func saveAsked(ctx context.Context, tx *sql.Tx, run runRow, now Wait) error {
	text := ""
	if len(now.Asked) > 0 {
		raw, err := json.Marshal(askedIn{Attempt: run.Attempt, Unanswered: now.Expired, Questions: now.Asked})
		if err != nil {
			return err
		}
		text = string(raw)
	}
	_, err := tx.ExecContext(ctx, `UPDATE routine_runs SET asked = ?1 WHERE id = ?2 AND asked <> ?1`, text, run.ID)
	return err
}

func forgetAsked(ctx context.Context, tx *sql.Tx, routine int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE routine_runs SET asked = '' WHERE routine_id = ?1 AND asked <> '' AND id < (SELECT max(id) FROM routine_runs WHERE routine_id = ?1)`, routine)
	return err
}

func askedBy(ctx context.Context, q querier, run runRow) ([]Question, bool, error) {
	var text string
	if err := q.QueryRowContext(ctx, `SELECT asked FROM routine_runs WHERE id = ?`, run.ID).Scan(&text); err != nil || text == "" {
		return []Question{}, false, err
	}
	var asked askedIn
	if err := json.Unmarshal([]byte(text), &asked); err != nil {
		return []Question{}, false, err
	}
	if asked.Attempt != run.Attempt {
		return []Question{}, false, nil
	}
	return asked.Questions, asked.Unanswered, nil
}

func (s *Service) ForgetEndedOffers(ctx context.Context) error {
	found, err := ids(ctx, s.db, `SELECT DISTINCT routine_id FROM routine_runs WHERE asked <> '' AND state IN ('done', 'failed') ORDER BY routine_id`)
	if err != nil {
		return err
	}
	for _, id := range found {
		if err := s.tx(ctx, func(tx *sql.Tx) error { return s.forgetEndedOffer(ctx, tx, id) }); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) forgetEndedOffer(ctx context.Context, tx *sql.Tx, routine int64) error {
	r, err := s.scan(tx.QueryRowContext(ctx, `SELECT `+columns+` FROM routines WHERE routines.id = ?`, routine))
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	newest, err := lastRun(ctx, tx, routine)
	if err != nil || newest == nil {
		return err
	}
	until, err := s.offered(r, *newest)
	if err != nil {
		return err
	}
	if until != nil || newest.State == RunStarting || newest.State == RunRunning {
		return forgetAsked(ctx, tx, routine)
	}
	_, err = tx.ExecContext(ctx, `UPDATE routine_runs SET asked = '' WHERE routine_id = ? AND asked <> ''`, routine)
	return err
}

func (s *Service) Maintain(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if err := s.ForgetEndedOffers(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("routines: forgetting what expired runs had asked", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
