package recordstore

import (
	"context"
	"encoding/json"

	"taskto.ai/taskto/internal/retention"
)

const (
	SpaceHeldCollection = retention.SpaceHeldCollection
	SpaceRecordHeld     = retention.SpaceRecordHeld
)

const countDeletedSQL = `SELECT count(*) FROM records r JOIN record_collections c ON c.id = r.collection_id
	WHERE r.deleted_at IS NOT NULL AND ` + retention.DeletedBeforeSQL + ` AND ` + notAppsOwn + ` AND NOT ` + SpaceRecordHeld

const expiredIDsSQL = `SELECT r.id FROM records r JOIN record_collections c ON c.id = r.collection_id
	WHERE r.deleted_at IS NOT NULL AND ` + retention.DeletedBeforeSQL + ` AND ` + notAppsOwn + ` AND NOT ` + SpaceRecordHeld + ` ORDER BY r.deleted_at, r.id LIMIT ?`

func CountDeletedBefore(ctx context.Context, q retention.Counter, cutoffs retention.Cutoffs) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, countDeletedSQL, cutoffs.QueryArgs()...).Scan(&n)
	return n, err
}

func CountDeletedInSpaceBefore(ctx context.Context, q retention.Counter, space, generation int64, cutoff string) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM records r JOIN record_collections c ON c.id = r.collection_id
		WHERE c.space_id = ? AND c.space_generation = ? AND r.deleted_at IS NOT NULL AND r.deleted_at < ?`, space, generation, cutoff).Scan(&n)
	return n, err
}

func PurgeDeleted(ctx context.Context, q retention.Querier, cutoffs retention.Cutoffs, limit int) (int, error) {
	rows, err := q.QueryContext(ctx, expiredIDsSQL, cutoffs.QueryArgs(limit)...)
	if err != nil {
		return 0, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return 0, err
	}
	if _, err := q.ExecContext(ctx, `DELETE FROM record_history WHERE record_id IN (SELECT id FROM records
		WHERE deleted_at IS NOT NULL AND id IN (SELECT value FROM json_each(?)))`, string(list)); err != nil {
		return 0, err
	}
	res, err := q.ExecContext(ctx, `DELETE FROM records WHERE deleted_at IS NOT NULL AND id IN (SELECT value FROM json_each(?))`, string(list))
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}
