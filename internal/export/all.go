package export

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/conversations"
)

type workspaceSnapshot struct {
	Membership auth.Membership
	Generation int64
}

type allManifest struct {
	Format     int            `json:"format"`
	Scope      string         `json:"scope"`
	ExportedAt string         `json:"exported_at"`
	Workspaces []allWorkspace `json:"workspaces"`
}
type allWorkspace struct {
	ID      int64  `json:"id"`
	Name    string `json:"name,omitempty"`
	Dir     string `json:"dir,omitempty"`
	Omitted string `json:"omitted,omitempty"`
}

func (s *Service) allFlow() flow {
	return flow{tickets: s.allTickets, gate: s.allGate, base: func(int64) string { return AllPath + "/" }, prepare: s.prepareAll,
		record: s.recordAll}
}
func (s *Service) startAll(w http.ResponseWriter, r *http.Request) { s.handleStart(w, r, s.allFlow()) }
func (s *Service) downloadAll(w http.ResponseWriter, r *http.Request) {
	s.handleDownload(w, r, s.allFlow())
}
func (s *Service) prepareAll(_ context.Context, u auth.User, _ auth.Membership) (*run, error) {
	return &run{svc: s, user: u, at: s.now().UTC(), all: []workspaceSnapshot{}}, nil
}
func (s *Service) recordAll(ctx context.Context, tx *sql.Tx, u auth.User, _ auth.Membership, ex *run) error {
	rows, err := tx.QueryContext(ctx, `SELECT w.id,w.name,m.role,w.locale,m.generation FROM memberships m JOIN workspaces w ON w.id=m.workspace_id JOIN users u ON u.id=m.user_id WHERE m.user_id=? AND u.disabled_at IS NULL ORDER BY w.id`, u.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var item workspaceSnapshot
		m := &item.Membership
		if err := rows.Scan(&m.WorkspaceID, &m.WorkspaceName, &m.Role, &m.Locale, &item.Generation); err != nil {
			return err
		}
		ex.all = append(ex.all, item)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, w := range ex.all {
		if err := audit.Record(ctx, tx, audit.Event{Workspace: w.Membership.WorkspaceID, Actor: u.ID, Action: audit.AllDataExportStarted, TargetType: audit.TargetUser, Target: u.ID}); err != nil {
			ex.all = []workspaceSnapshot{}
			return err
		}
	}
	return nil
}
func (ex *run) checkPersonal(ctx context.Context) error {
	var n int
	err := ex.svc.db.QueryRowContext(ctx, `SELECT count(*) FROM memberships m JOIN users u ON u.id=m.user_id WHERE m.user_id=? AND m.workspace_id=? AND m.generation=? AND u.disabled_at IS NULL`, ex.user.ID, ex.ws.WorkspaceID, ex.generation).Scan(&n)
	if err != nil {
		return err
	}
	if n == 0 {
		return errLostAccess
	}
	return nil
}
func (ex *run) checkConversation(ctx context.Context, c conversations.Conversation) error {
	if err := ex.checkPersonal(ctx); err != nil {
		return err
	}
	return ex.svc.conversations.ExportCheck(ctx, ex.user.ID, c)
}
func (ex *run) writeAll(ctx context.Context) error {
	mf := allManifest{Format: Format, Scope: "all_workspaces", ExportedAt: ex.at.Format(time.RFC3339), Workspaces: []allWorkspace{}}
	for _, snap := range ex.all {
		item := allWorkspace{ID: snap.Membership.WorkspaceID}
		probe := &run{svc: ex.svc, user: ex.user, ws: snap.Membership, generation: snap.Generation, allMode: true}
		err := probe.checkPersonal(ctx)
		if errors.Is(err, errLostAccess) {
			item.Omitted = "access_lost"
			mf.Workspaces = append(mf.Workspaces, item)
			continue
		}
		if err != nil {
			return err
		}
		child, err := ex.svc.prepare(ctx, ex.user, snap.Membership)
		if err != nil {
			return err
		}
		child.zw = ex.zw
		child.allMode = true
		child.generation = snap.Generation
		child.prefix = "workspaces/" + strconv.FormatInt(item.ID, 10) + "-" + slug(snap.Membership.WorkspaceName)
		item.Name = snap.Membership.WorkspaceName
		item.Dir = child.prefix
		if err := child.writeContent(ctx); err != nil {
			return fmt.Errorf("workspace export: %w", err)
		}
		if err := child.checkPersonal(ctx); err != nil {
			return err
		}
		mf.Workspaces = append(mf.Workspaces, item)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	w, err := ex.zw.Create("manifest.json")
	if err != nil {
		return err
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err = enc.Encode(mf); err != nil {
		return err
	}
	return ex.closeZip(ctx)
}
