package budgets

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/currency"
	"taskto.ai/taskto/internal/scimgroups"
)

type GroupCap struct {
	ID      int64   `json:"id"`
	Name    string  `json:"name"`
	Members int64   `json:"members"`
	Cap     *string `json:"cap"`
}

type GroupCaps struct {
	Currency string     `json:"currency"`
	Groups   []GroupCap `json:"groups" apitypes:"nonnull"`
}

func (s *Service) GroupCaps(ctx context.Context, workspace int64) (GroupCaps, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return GroupCaps{}, err
	}
	defer func() { _ = tx.Rollback() }()
	out := GroupCaps{Groups: []GroupCap{}}
	if err := tx.QueryRowContext(ctx, `SELECT currency FROM usage_price_versions WHERE workspace_id = ? ORDER BY version DESC LIMIT 1`, workspace).Scan(&out.Currency); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return GroupCaps{}, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT g.id, g.display_name, (SELECT count(*) FROM scim_group_members gm WHERE gm.group_id = g.id), b.cap_micro
		FROM scim_groups g LEFT JOIN usage_group_budgets b ON b.group_id = g.id AND b.workspace_id = g.workspace_id
		WHERE g.workspace_id = ? ORDER BY g.display_name, g.id LIMIT ?`, workspace, scimgroups.MaxGroups)
	if err != nil {
		return GroupCaps{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var g GroupCap
		var micro sql.NullInt64
		if err := rows.Scan(&g.ID, &g.Name, &g.Members, &micro); err != nil {
			return GroupCaps{}, err
		}
		if micro.Valid {
			c := text(micro.Int64)
			g.Cap = &c
		}
		out.Groups = append(out.Groups, g)
	}
	return out, rows.Err()
}

func (s *Service) groupWrite(ctx context.Context, workspace, actor, group int64, change func(tx *sql.Tx) (cleared, changed bool, err error)) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if role, member, err := auth.MemberRole(ctx, tx, workspace, actor); err != nil {
		return err
	} else if !member || role != auth.RoleAdmin {
		return apierr.New(http.StatusForbidden, apierr.CodeAdminOnly, "only a workspace admin can change a group's cap")
	}
	var found bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM scim_groups WHERE id = ? AND workspace_id = ?)`, group, workspace).Scan(&found); err != nil {
		return err
	}
	if !found {
		return apierr.New(http.StatusNotFound, apierr.CodeSCIMGroupNotFound, "group not found")
	}
	code, err := s.priceCurrency(ctx, tx, workspace)
	if err != nil {
		return err
	}
	cleared, changed, err := change(tx)
	if err != nil || !changed {
		return err
	}
	if err := audit.Record(ctx, tx, audit.Event{
		Workspace: workspace, Actor: actor, Action: audit.UsageGroupBudgetChanged, TargetType: audit.TargetSCIMGroup, Target: group,
		Details: audit.Details{"currency": code, "cleared": cleared},
	}); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) SetGroupCap(ctx context.Context, workspace, actor, group int64, amount string) error {
	micro, err := currency.ParsePrice(amount)
	if err != nil {
		return apierr.New(http.StatusBadRequest, apierr.CodeBudgetCapInvalid, "a cap is an amount from 0 to 1000000 with at most 6 decimals")
	}
	return s.groupWrite(ctx, workspace, actor, group, func(tx *sql.Tx) (bool, bool, error) {
		_, err := tx.ExecContext(ctx, `INSERT INTO usage_group_budgets (group_id, workspace_id, cap_micro, updated_at) VALUES (?, ?, ?, ?)
			ON CONFLICT (group_id) DO UPDATE SET cap_micro = excluded.cap_micro, updated_at = excluded.updated_at`,
			group, workspace, micro, s.now().UTC().Format(timeFormat))
		return false, err == nil, err
	})
}

func (s *Service) ClearGroupCap(ctx context.Context, workspace, actor, group int64) error {
	return s.groupWrite(ctx, workspace, actor, group, func(tx *sql.Tx) (bool, bool, error) {
		res, err := tx.ExecContext(ctx, `DELETE FROM usage_group_budgets WHERE group_id = ? AND workspace_id = ?`, group, workspace)
		if err != nil {
			return true, false, err
		}
		n, err := res.RowsAffected()
		return true, n > 0, err
	})
}

func (s *Service) groupRoutes(mux *http.ServeMux, accounts *auth.Service, base string) {
	guard := func(h http.HandlerFunc) http.Handler {
		admin := accounts.RequireAdmin(h)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			admin.ServeHTTP(w, r)
		})
	}
	mux.Handle("GET "+base, guard(s.handleGroupCaps))
	mux.Handle("PUT "+base+"/{group}", guard(s.handleSetGroupCap))
	mux.Handle("DELETE "+base+"/{group}", guard(s.handleClearGroupCap))
}

func groupOf(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("group"), 10, 64)
	if err != nil || id < 1 {
		apierr.Write(w, http.StatusNotFound, apierr.CodeSCIMGroupNotFound, "group not found")
		return 0, false
	}
	return id, true
}

type groupAmount struct {
	Amount string `json:"amount"`
}

func (s *Service) handleGroupCaps(w http.ResponseWriter, r *http.Request) {
	workspace, _ := caller(r)
	s.respondGroups(w, r, workspace)
}

func (s *Service) handleSetGroupCap(w http.ResponseWriter, r *http.Request) {
	var in groupAmount
	if !apierr.ReadJSON(w, r, &in, maxBody) {
		return
	}
	group, ok := groupOf(w, r)
	if !ok {
		return
	}
	workspace, actor := caller(r)
	if err := s.SetGroupCap(r.Context(), workspace, actor, group, in.Amount); err != nil {
		fail(w, r, err)
		return
	}
	s.respondGroups(w, r, workspace)
}

func (s *Service) handleClearGroupCap(w http.ResponseWriter, r *http.Request) {
	group, ok := groupOf(w, r)
	if !ok {
		return
	}
	workspace, actor := caller(r)
	if err := s.ClearGroupCap(r.Context(), workspace, actor, group); err != nil {
		fail(w, r, err)
		return
	}
	s.respondGroups(w, r, workspace)
}

func (s *Service) respondGroups(w http.ResponseWriter, r *http.Request, workspace int64) {
	out, err := s.GroupCaps(r.Context(), workspace)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, out)
}
