package conversations

import (
	"context"
	"database/sql"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
)

var ErrRoutineAsksOnly = apierr.New(http.StatusConflict, apierr.CodeRoutineAsksOnly, "a routine's run is going in this conversation, so its coding agent always asks: wait for the run to end")

func refuseRoutineAllowAll(ctx context.Context, tx *sql.Tx, conversation int64) error {
	var open bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversations c JOIN routine_runs rr
			ON rr.id = CAST(substr(c.origin, length('routine-run:') + 1) AS INTEGER)
		WHERE c.id = ? AND c.origin_kind = 'routine' AND rr.state IN ('starting', 'running'))`, conversation).Scan(&open)
	if err != nil {
		return err
	}
	if open {
		return ErrRoutineAsksOnly
	}
	return nil
}
