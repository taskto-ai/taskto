package retention

import (
	"context"
	"time"
)

const (
	KindSpaceHold = "space"
	KindAuditHold = "audit_range"

	spaceHeldHead = `EXISTS (SELECT 1 FROM legal_holds lh WHERE lh.kind = 'space' AND lh.released_at IS NULL AND lh.space_id = `
	spaceHeldTail = ` AND lh.space_generation = `

	SpaceHeldCollection = spaceHeldHead + `c.space_id` + spaceHeldTail + `c.space_generation)`

	spaceReleasedHead = `EXISTS (SELECT 1 FROM legal_hold_releases lr JOIN legal_holds lh ON lh.id = lr.hold_id
		WHERE lr.ended_at IS NULL AND lh.kind = 'space' AND lh.space_id = c.space_id AND lh.space_generation = c.space_generation`
	spaceReleasedTail = ` AND r.deleted_at >= lr.deleted_before)`

	SpaceRecordHeld = `(` + SpaceHeldCollection + ` OR ` + spaceReleasedHead + spaceReleasedTail + `)`

	SpaceRecordInForceExcept = `EXISTS (SELECT 1 FROM legal_holds lh WHERE lh.kind = 'space' AND lh.released_at IS NULL AND lh.id <> ?
		AND lh.space_id = c.space_id AND lh.space_generation = c.space_generation)`

	auditCovers = `lh.kind = 'audit_range' AND lh.workspace_id = e.workspace_id AND e.at >= lh.range_from
		AND (lh.range_to IS NULL OR e.at < lh.range_to)`
	auditReleased = `EXISTS (SELECT 1 FROM legal_hold_releases lr JOIN legal_holds lh ON lh.id = lr.hold_id
		WHERE lr.ended_at IS NULL AND e.at >= lr.deleted_before AND ` + auditCovers + `)`

	auditOwnEvent   = `e.target_type = 'legal_hold' AND lh.id = e.target_id AND lh.workspace_id = e.workspace_id`
	auditOwnInForce = `(e.target_type = 'legal_hold' AND EXISTS (SELECT 1 FROM legal_holds lh WHERE lh.released_at IS NULL AND ` + auditOwnEvent + `))`

	AuditEventHeld = `(EXISTS (SELECT 1 FROM legal_holds lh WHERE lh.released_at IS NULL AND ` + auditCovers + `) OR ` + auditReleased + ` OR ` + auditOwnInForce + `)`

	AuditEventExempt = `(e.action = 'audit_retention_changed' OR e.action GLOB 'legal_hold_*')`

	AuditEventInForce = `(EXISTS (SELECT 1 FROM legal_holds lh WHERE lh.released_at IS NULL AND ` + auditCovers + `) OR ` + auditOwnInForce + `)`

	AuditEventInForceExcept = `EXISTS (SELECT 1 FROM legal_holds lh WHERE lh.released_at IS NULL AND lh.id <> ? AND ((` + auditCovers + `) OR (` + auditOwnEvent + `)))`

	AuditEventOfHold = `(e.target_type = 'legal_hold' AND e.target_id = ?)`

	PublicationCopyHeld = `EXISTS (SELECT 1 FROM legal_holds lh WHERE lh.kind = 'space' AND lh.released_at IS NULL
		AND lh.workspace_id = p.workspace_id AND lh.space_id = p.space_id AND lh.space_generation = p.space_generation)`
)

func SpaceIsHeld(ctx context.Context, q Counter, spaceID, generation int64) (bool, error) {
	var held bool
	err := q.QueryRowContext(ctx, `SELECT `+spaceHeldHead+`?`+spaceHeldTail+`?)`, spaceID, generation).Scan(&held)
	return held, err
}

func EndReleases(ctx context.Context, q Querier, holdKind string, now time.Time) error {
	_, err := q.ExecContext(ctx, `UPDATE legal_hold_releases SET ended_at = ?
		WHERE ended_at IS NULL AND as_of <= ? AND hold_id IN (SELECT id FROM legal_holds WHERE kind = ?)`,
		Stamp(now), Stamp(now), holdKind)
	return err
}
