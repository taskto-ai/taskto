package routines

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/schedule"
)

type AdminRoutine struct {
	OnceOn       string            `json:"once_on,omitempty"`
	EndDate      string            `json:"end_date,omitempty"`
	Ended        bool              `json:"ended,omitempty"`
	ID           int64             `json:"id"`
	OwnerID      int64             `json:"owner_id"`
	OwnerName    string            `json:"owner_name"`
	Title        string            `json:"title"`
	Calendar     schedule.Calendar `json:"calendar"`
	HasPrecheck  bool              `json:"has_precheck"`
	PausedAt     *string           `json:"paused_at"`
	PausedReason string            `json:"paused_reason"`
	NextRunAt    *string           `json:"next_run_at"`
	LastRun      *Run              `json:"last_run"`
	LastCheck    *AdminCheck       `json:"last_check"`
}

type AdminCheck struct {
	State     string `json:"state"`
	Exit      *int   `json:"exit"`
	ErrorCode string `json:"error_code"`
	At        string `json:"at"`
}

var ErrNotAdmin = apierr.New(http.StatusForbidden, apierr.CodeAdminOnly, "only a workspace admin can do this")

func mustAdmin(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, workspace, user int64) error {
	role, member, err := auth.MemberRole(ctx, q, workspace, user)
	if err != nil {
		return err
	}
	if !member || role != auth.RoleAdmin {
		return ErrNotAdmin
	}
	return nil
}

type AdminRoutineList struct {
	Routines []AdminRoutine `json:"routines" apitypes:"nonnull"`
}

type adminToggle struct {
	Enabled *bool `json:"enabled"`
}

func adminView(r Routine, owner int64, name string) AdminRoutine {
	view := AdminRoutine{ID: r.ID, OwnerID: owner, OwnerName: name, Title: r.Title, HasPrecheck: r.Precheck != "",
		Calendar: r.Calendar, OnceOn: r.OnceOn, EndDate: r.EndDate, Ended: r.Ended,
		PausedAt: r.PausedAt, PausedReason: r.PausedReason, NextRunAt: r.NextRunAt, LastRun: r.LastRun}
	if c := r.LastCheck; c != nil {
		view.LastCheck = &AdminCheck{State: c.State, Exit: c.Exit, ErrorCode: c.ErrorCode, At: c.At}
	}
	return view
}

func (s *Service) ListAll(ctx context.Context, workspace, admin int64) ([]AdminRoutine, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := mustAdmin(ctx, tx, workspace, admin); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+columns+`, routines.owner_id, users.name FROM routines JOIN users ON users.id = routines.owner_id
		WHERE routines.workspace_id = ? AND `+activeOwner+` ORDER BY routines.id`, workspace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []AdminRoutine
	for rows.Next() {
		var owner int64
		var name string
		r, err := s.scan(ownerFirst{row: rows, owner: &owner, name: &name})
		if err != nil {
			return nil, err
		}
		all = append(all, adminView(r, owner, name))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].LastRun, err = lastRun(ctx, tx, all[i].ID); err != nil {
			return nil, err
		}
	}
	return all, nil
}

type ownerFirst struct {
	row   scanner
	owner *int64
	name  *string
}

func (o ownerFirst) Scan(dest ...any) error {
	return o.row.Scan(append(dest, o.owner, o.name)...)
}

func (s *Service) SetEnabled(ctx context.Context, workspace, admin, id int64, enabled bool) (AdminRoutine, error) {
	var result AdminRoutine
	err := s.tx(ctx, func(tx *sql.Tx) error {
		if err := mustAdmin(ctx, tx, workspace, admin); err != nil {
			return err
		}
		var owner int64
		var name string
		err := tx.QueryRowContext(ctx, `SELECT routines.owner_id, users.name FROM routines JOIN users ON users.id = routines.owner_id
			WHERE routines.id = ? AND routines.workspace_id = ? AND `+activeOwner, id, workspace).Scan(&owner, &name)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		current, err := s.find(ctx, tx, workspace, owner, id)
		if err != nil {
			return err
		}
		if enabled && current.PausedAt != nil && current.PausedReason == PauseRestore {
			return ErrRestored
		}
		if enabled && current.Model.Account != "" && current.PausedAt != nil && current.PausedReason != PauseAdmin {
			return ErrOwnerResumes
		}
		if enabled {
			if err = s.canStart(ctx, tx, owner, current); err != nil {
				return err
			}
		}
		if enabled == (current.PausedAt == nil) {
			result = adminView(current, owner, name)
			return nil
		}
		at := s.stamp()
		if enabled {
			_, err = tx.ExecContext(ctx, `UPDATE routines SET paused_at = NULL, paused_reason = '', failures_in_row = 0, updated_at = ?, version = version + 1 WHERE id = ?`, at, id)
			if err == nil {
				_, err = tx.ExecContext(ctx, `DELETE FROM routine_agent_calls WHERE routine_id = ?`, id)
			}
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE routines SET paused_at = ?, final_run_id = NULL, paused_reason = ?, updated_at = ?, version = version + 1 WHERE id = ?`, at, PauseAdmin, at, id)
		}
		if err != nil {
			return err
		}
		updated, err := s.find(ctx, tx, workspace, owner, id)
		if err != nil {
			return err
		}
		if err := s.arm(ctx, tx, owner, updated, enabled); err != nil {
			return err
		}
		if !enabled {
			if err := s.cancelStarting(ctx, tx, owner, id); err != nil {
				return err
			}
			if err := s.oweStops(ctx, tx, updated); err != nil {
				return err
			}
		}
		if err := audit.Record(ctx, tx, audit.Event{Workspace: workspace, Actor: admin, Action: audit.RoutineAdminSet,
			TargetType: audit.TargetRoutine, Target: id, Details: audit.Details{"user_id": owner, "enabled": enabled}}); err != nil {
			return err
		}
		result = adminView(updated, owner, name)
		return nil
	})
	return result, err
}

func (s *Service) adminRoutes(mux *http.ServeMux, accounts *auth.Service) {
	const base = "/api/workspaces/{workspace}/admin/routines"
	mux.Handle("GET "+base, accounts.RequireAdmin(http.HandlerFunc(s.handleAdminList)))
	mux.Handle("PATCH "+base+"/{routine}", accounts.RequireAdmin(http.HandlerFunc(s.handleAdminToggle)))
}

func (s *Service) handleAdminList(w http.ResponseWriter, r *http.Request) {
	admin, workspace := caller(r)
	list, err := s.ListAll(r.Context(), workspace, admin)
	if err != nil {
		fail(w, r, err)
		return
	}
	if list == nil {
		list = []AdminRoutine{}
	}
	writeJSON(w, http.StatusOK, AdminRoutineList{Routines: list})
}

func (s *Service) handleAdminToggle(w http.ResponseWriter, r *http.Request) {
	admin, workspace := caller(r)
	id, ok := routineID(r)
	if !ok {
		fail(w, r, ErrNotFound)
		return
	}
	var req adminToggle
	if !readJSON(w, r, &req) {
		return
	}
	if req.Enabled == nil {
		fail(w, r, errNoFields)
		return
	}
	updated, err := s.SetEnabled(r.Context(), workspace, admin, id, *req.Enabled)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}
