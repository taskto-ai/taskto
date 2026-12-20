package retention

import "context"

const (
	spaceHeldHead = `EXISTS (SELECT 1 FROM legal_holds lh WHERE lh.kind = 'space' AND lh.released_at IS NULL AND lh.space_id = `
	spaceHeldTail = ` AND lh.space_generation = `

	SpaceHeldCollection = spaceHeldHead + `c.space_id` + spaceHeldTail + `c.space_generation)`

	AuditEventHeld = `EXISTS (SELECT 1 FROM legal_holds lh WHERE lh.kind = 'audit_range' AND lh.released_at IS NULL
		AND lh.workspace_id = e.workspace_id AND e.at >= lh.range_from AND (lh.range_to IS NULL OR e.at < lh.range_to))`
)

func SpaceIsHeld(ctx context.Context, q Counter, spaceID, generation int64) (bool, error) {
	var held bool
	err := q.QueryRowContext(ctx, `SELECT `+spaceHeldHead+`?`+spaceHeldTail+`?)`, spaceID, generation).Scan(&held)
	return held, err
}
