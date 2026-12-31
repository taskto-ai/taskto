package routines

import (
	"context"
	"database/sql"
	"encoding/json"

	"taskto.ai/taskto/internal/apierr"
)

type Question struct {
	Tool     string `json:"tool"`
	Kind     string `json:"kind"`
	Input    string `json:"input"`
	InputCut bool   `json:"input_cut"`
}

type askedIn struct {
	Attempt   int        `json:"attempt"`
	Questions []Question `json:"questions"`
}

func continuable(code string) bool {
	return expiredApproval(code) || apierr.Code(code) == apierr.CodeRoutineEffectsUnknown
}

func saveAsked(ctx context.Context, tx *sql.Tx, run runRow, asked []Question) error {
	text := ""
	if len(asked) > 0 {
		raw, err := json.Marshal(askedIn{Attempt: run.Attempt, Questions: asked})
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

func askedBy(ctx context.Context, q querier, run runRow) ([]Question, error) {
	var text string
	if err := q.QueryRowContext(ctx, `SELECT asked FROM routine_runs WHERE id = ?`, run.ID).Scan(&text); err != nil || text == "" {
		return []Question{}, err
	}
	var asked askedIn
	if err := json.Unmarshal([]byte(text), &asked); err != nil {
		return []Question{}, err
	}
	if asked.Attempt != run.Attempt {
		return []Question{}, nil
	}
	return asked.Questions, nil
}
