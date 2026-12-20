package budgets

import (
	"context"
	"database/sql"
)

const (
	SourcePerson    = "person"
	SourceGroup     = "group"
	SourceDefault   = "default"
	SourceNone      = "none"
	SourceUnlimited = "unlimited"
)

type effective struct {
	micro     int64
	capped    bool
	source    string
	groupID   int64
	groupName string
}

type capRow struct {
	user      int64
	name      string
	hasOwn    bool
	own       sql.NullInt64
	fallback  sql.NullInt64
	group     sql.NullInt64
	groupID   sql.NullInt64
	groupName sql.NullString
}

func (r capRow) decide() effective {
	if r.hasOwn {
		if r.own.Valid {
			return effective{micro: r.own.Int64, capped: true, source: SourcePerson}
		}
		return effective{source: SourceUnlimited}
	}
	if r.group.Valid && (!r.fallback.Valid || r.group.Int64 <= r.fallback.Int64) {
		return effective{micro: r.group.Int64, capped: true, source: SourceGroup, groupID: r.groupID.Int64, groupName: r.groupName.String}
	}
	if r.fallback.Valid {
		return effective{micro: r.fallback.Int64, capped: true, source: SourceDefault}
	}
	return effective{source: SourceNone}
}

const effectiveCapsSQL = `WITH group_caps AS (
	SELECT gm.user_id AS user_id, gb.cap_micro AS cap_micro, g.id AS group_id, g.display_name AS group_name,
		row_number() OVER (PARTITION BY gm.user_id ORDER BY gb.cap_micro, g.id) AS rank
	FROM scim_group_members gm
	JOIN scim_groups g ON g.id = gm.group_id AND g.workspace_id = ?1
	JOIN usage_group_budgets gb ON gb.group_id = g.id AND gb.workspace_id = g.workspace_id
)
SELECT m.user_id, u.name, ob.user_id IS NOT NULL, ob.cap_micro, d.cap_micro, gc.cap_micro, gc.group_id, gc.group_name
FROM memberships m
JOIN users u ON u.id = m.user_id
LEFT JOIN usage_budgets ob ON ob.workspace_id = m.workspace_id AND ob.user_id = m.user_id
LEFT JOIN usage_budgets d ON d.workspace_id = m.workspace_id AND d.user_id IS NULL
LEFT JOIN group_caps gc ON gc.user_id = m.user_id AND gc.rank = 1
WHERE m.workspace_id = ?1 AND (?2 = 0 OR m.user_id = ?2)
ORDER BY u.name, u.id
LIMIT ?3`

func capRows(ctx context.Context, q querier, workspace, user int64, limit int) ([]capRow, error) {
	rows, err := q.QueryContext(ctx, effectiveCapsSQL, workspace, user, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []capRow
	for rows.Next() {
		var r capRow
		if err := rows.Scan(&r.user, &r.name, &r.hasOwn, &r.own, &r.fallback, &r.group, &r.groupID, &r.groupName); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func effectiveCapOf(ctx context.Context, q querier, workspace, user int64) (effective, error) {
	rows, err := capRows(ctx, q, workspace, user, 1)
	if err != nil || len(rows) == 0 {
		return effective{source: SourceNone}, err
	}
	return rows[0].decide(), nil
}
