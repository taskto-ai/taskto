package access

import (
	"context"
	"database/sql"
	"errors"
)

func SpaceRowCheck(db *sql.DB) func(ctx context.Context, s Space) (bool, error) {
	return func(ctx context.Context, s Space) (bool, error) {
		var one int
		err := db.QueryRowContext(ctx,
			`SELECT 1 FROM spaces WHERE id = ? AND workspace_id = ? AND (? = 0 OR generation = ?)`,
			s.ID, s.WorkspaceID, s.Generation, s.Generation).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	}
}
