package audit

import (
	"context"
	"database/sql"
)

const (
	ExportMaxEvents = 100_000
	exportBatch     = 500
)

type Counter interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type ExportPlan struct {
	Workspace int64
	Query     Query
	After     int64
	Events    int64
	FirstAt   string
	LastAt    string
	LastID    int64
	More      bool
}

func PlanExport(ctx context.Context, q Counter, workspace int64, query Query, after int64) (ExportPlan, error) {
	if workspace <= 0 {
		return ExportPlan{}, ErrNoWorkspace
	}
	plan := ExportPlan{Workspace: workspace, Query: query, After: max(after, 0)}
	where, args := filterSQL(workspace, query)
	err := q.QueryRowContext(ctx, `SELECT count(*), coalesce(min(at), ''), coalesce(max(at), ''), coalesce(max(id), 0) FROM
		(SELECT id, at FROM audit_events WHERE `+where+` AND id > ? ORDER BY id LIMIT ?)`,
		append(args, plan.After, ExportMaxEvents)...).Scan(&plan.Events, &plan.FirstAt, &plan.LastAt, &plan.LastID)
	if err != nil {
		return ExportPlan{}, err
	}
	if plan.Events < ExportMaxEvents {
		return plan, nil
	}
	err = q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM audit_events WHERE `+where+` AND id > ?)`,
		append(args, plan.LastID)...).Scan(&plan.More)
	return plan, err
}

func (p ExportPlan) Details(viaToken bool) Details {
	via := "session"
	if viaToken {
		via = "token"
	}
	d := Details{"events": p.Events, "more": p.More, "via": via}
	if p.Events > 0 {
		d["first_at"], d["last_at"] = p.FirstAt, p.LastAt
	}
	return d
}

func StreamExport(ctx context.Context, db *sql.DB, plan ExportPlan, emit func(Entry) error) error {
	if plan.Workspace <= 0 {
		return ErrNoWorkspace
	}
	where, args := filterSQL(plan.Workspace, plan.Query)
	names := resolver{ctx: ctx, db: db, workspace: plan.Workspace}
	after, sent := plan.After, int64(0)
	for sent < plan.Events && after < plan.LastID {
		rows, err := readBatch(ctx, db, where, args, after, plan.LastID, int(min(exportBatch, plan.Events-sent)))
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		for _, r := range rows {
			e := Entry{Row: r}
			if r.ActorID != nil {
				if e.Actor, err = names.member(*r.ActorID, ""); err != nil {
					return err
				}
			}
			if e.TargetUser, e.TargetName, err = names.target(r); err != nil {
				return err
			}
			if err := emit(e); err != nil {
				return err
			}
			after = r.ID
			sent++
		}
	}
	return nil
}

func readBatch(ctx context.Context, db *sql.DB, where string, args []any, after, last int64, limit int) ([]Row, error) {
	stmt, all := batchSQL(where, args, after, last, limit)
	rows, err := db.QueryContext(ctx, stmt, all...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Row
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func batchSQL(where string, args []any, after, last int64, limit int) (stmt string, all []any) {
	stmt = `SELECT ` + rowColumns + ` FROM audit_events WHERE ` + where + ` AND id > ? AND id <= ? ORDER BY id LIMIT ?`
	return stmt, append(append([]any{}, args...), after, last, limit)
}
