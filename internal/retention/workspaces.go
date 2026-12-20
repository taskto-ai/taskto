package retention

import (
	"context"
	"fmt"
	"strings"
	"time"
)

type WorkspaceWindow struct {
	Workspace int64
	Keep      time.Duration
	ChangedAt time.Time
	Version   int64
	Finished  int64
}

func (w WorkspaceWindow) Pending() bool { return w.Version > w.Finished }

func (w WorkspaceWindow) Cutoff(now time.Time) time.Time {
	at := now
	if w.Pending() && w.ChangedAt.Before(now) {
		at = w.ChangedAt
	}
	return at.Add(-w.Keep)
}

func WorkspaceWindows(ctx context.Context, q Querier) ([]WorkspaceWindow, error) {
	rows, err := q.QueryContext(ctx, `SELECT r.workspace_id, r.keep_days, r.updated_at, r.version, COALESCE(p.finished_version, 0)
		FROM workspace_audit_retention r
		LEFT JOIN workspace_audit_retention_passes p ON p.workspace_id = r.workspace_id
		WHERE r.keep_days IS NOT NULL
		ORDER BY r.workspace_id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []WorkspaceWindow
	for rows.Next() {
		var w WorkspaceWindow
		var days int64
		var changed string
		if err := rows.Scan(&w.Workspace, &days, &changed, &w.Version, &w.Finished); err != nil {
			return nil, err
		}
		w.Keep = time.Duration(days) * 24 * time.Hour
		if w.ChangedAt, err = time.Parse(StampFormat, changed); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

type workspaceCutoff struct {
	Workspace int64
	Cutoff    string
}

type WorkspaceCutoffs struct {
	server     *time.Time
	workspaces []workspaceCutoff
	windows    []WorkspaceWindow
}

func ResolveWorkspaces(server Decision, windows []WorkspaceWindow, now time.Time) WorkspaceCutoffs {
	var c WorkspaceCutoffs
	if !server.Off() {
		at := server.Cutoff(now)
		c.server = &at
	}
	for _, w := range windows {
		if !server.Off() && w.Keep >= server.Keep {
			continue
		}
		cut := w.Cutoff(now)
		if c.server != nil && c.server.After(cut) {
			cut = *c.server
		}
		c.workspaces = append(c.workspaces, workspaceCutoff{Workspace: w.Workspace, Cutoff: Stamp(cut)})
		c.windows = append(c.windows, w)
	}
	return c
}

func (c WorkspaceCutoffs) ForWorkspace(workspace int64) (time.Time, bool) {
	for _, w := range c.workspaces {
		if w.Workspace == workspace {
			at, err := time.Parse(StampFormat, w.Cutoff)
			return at, err == nil
		}
	}
	if c.server == nil {
		return time.Time{}, false
	}
	return *c.server, true
}

func (c WorkspaceCutoffs) None() bool { return c.server == nil && len(c.workspaces) == 0 }

const workspaceCutoffSQL = `COALESCE((SELECT json_extract(w.value, '$.cutoff') FROM json_each(?) w
	WHERE json_extract(w.value, '$.workspace') = e.workspace_id), ?)`

const AuditExpiredSQL = `e.at < ? AND e.at < ` + workspaceCutoffSQL

func (c WorkspaceCutoffs) Args() []any {
	var list strings.Builder
	list.WriteByte('[')
	for i, w := range c.workspaces {
		if i > 0 {
			list.WriteByte(',')
		}
		fmt.Fprintf(&list, `{"workspace":%d,"cutoff":%q}`, w.Workspace, w.Cutoff)
	}
	list.WriteByte(']')
	if c.server == nil {
		return []any{list.String(), nil}
	}
	return []any{list.String(), Stamp(*c.server)}
}

func (c WorkspaceCutoffs) Latest() string {
	var latest string
	if c.server != nil {
		latest = Stamp(*c.server)
	}
	for _, w := range c.workspaces {
		if w.Cutoff > latest {
			latest = w.Cutoff
		}
	}
	return latest
}

func (c WorkspaceCutoffs) QueryArgs(extra ...any) []any {
	args := append([]any{c.Latest()}, c.Args()...)
	return append(args, extra...)
}

func (c WorkspaceCutoffs) End(ctx context.Context, q Querier, now time.Time) error {
	for _, w := range c.windows {
		if !w.Pending() || now.Before(w.ChangedAt) {
			continue
		}
		res, err := q.ExecContext(ctx, `UPDATE workspace_audit_retention_passes SET finished_version = ?
			WHERE workspace_id = ? AND finished_version < ?`, w.Version, w.Workspace, w.Version)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n > 0 {
			continue
		}
		if _, err := q.ExecContext(ctx, `INSERT INTO workspace_audit_retention_passes (workspace_id, finished_version)
			SELECT ?, ? WHERE NOT EXISTS (SELECT 1 FROM workspace_audit_retention_passes WHERE workspace_id = ?)`, w.Workspace, w.Version, w.Workspace); err != nil {
			return err
		}
	}
	return nil
}
