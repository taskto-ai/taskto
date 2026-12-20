package legalholds

import "context"

func SpaceHeld(ctx context.Context, q querier, workspace, space, generation int64) (bool, error) {
	var held bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM legal_holds
		WHERE workspace_id = ? AND kind = ? AND space_id = ? AND space_generation = ? AND released_at IS NULL)`,
		workspace, KindSpace, space, generation).Scan(&held)
	return held, err
}

func WorkspaceHeld(ctx context.Context, q querier, workspace int64) (bool, error) {
	var held bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM legal_holds WHERE workspace_id = ? AND released_at IS NULL)`, workspace).Scan(&held)
	return held, err
}
