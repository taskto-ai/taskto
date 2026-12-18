package auth

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
)

type orgActingKey struct{}

type OrganizationWorkspaceView struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Members int    `json:"members"`
}

type OrganizationView struct {
	Organization Organization                `json:"organization"`
	Workspaces   []OrganizationWorkspaceView `json:"workspaces" apitypes:"nonnull"`
}

func organizationOfAdmin(ctx context.Context, q queryer, userID int64) (Organization, bool, error) {
	var o Organization
	err := q.QueryRowContext(ctx, `SELECT o.id, o.name, o.created_at FROM organizations o
		JOIN organization_admins a ON a.organization_id = o.id WHERE a.user_id = ?`, userID).Scan(&o.ID, &o.Name, &o.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Organization{}, false, nil
	}
	return o, err == nil, err
}

func ensureActorMayManage(ctx context.Context, tx *sql.Tx, workspaceID int64) error {
	if err := EnsureActorEnabled(ctx, tx); err != nil {
		return err
	}
	if acting, _ := ctx.Value(orgActingKey{}).(bool); !acting {
		return nil
	}
	var ok bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM organization_admins a
		JOIN organization_workspaces ow ON ow.organization_id = a.organization_id
		WHERE a.user_id = ? AND ow.workspace_id = ?)`, audit.ActorFrom(ctx), workspaceID).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return errNoWorkspace
	}
	return nil
}

func viaOrganization(ctx context.Context, d audit.Details) audit.Details {
	if acting, _ := ctx.Value(orgActingKey{}).(bool); acting {
		d["org_admin"] = true
	}
	return d
}

func (s *Service) organizationAdminRoutes(mux *http.ServeMux) {
	const base = "/api/organization"
	const in = base + "/workspaces/{target}"
	mux.Handle("GET "+base, s.requireOrgAdmin(false, http.HandlerFunc(s.handleOrganizationView)))
	mux.Handle("GET "+in+"/members", s.requireOrgAdmin(true, http.HandlerFunc(s.handleOrgMembers)))
	mux.Handle("PATCH "+in+"/members/{user}", s.requireOrgAdmin(true, http.HandlerFunc(s.handleSetRole)))
	mux.Handle("DELETE "+in+"/members/{user}", s.requireOrgAdmin(true, http.HandlerFunc(s.handleRemoveMember)))
	mux.Handle("GET "+in+"/invites", s.requireOrgAdmin(true, http.HandlerFunc(s.handleInvites)))
	mux.Handle("POST "+in+"/invites", s.requireOrgAdmin(true, http.HandlerFunc(s.handleCreateInvite)))
	mux.Handle("DELETE "+in+"/invites/{invite}", s.requireOrgAdmin(true, http.HandlerFunc(s.handleDeleteInvite)))
}

func (s *Service) requireOrgAdmin(inWorkspace bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, _, ok := s.authenticate(w, r)
		if !ok {
			return
		}
		o, admin, err := organizationOfAdmin(r.Context(), s.db, u.ID)
		if err != nil {
			serverError(w, r, err)
			return
		}
		if !admin {
			apierr.Write(w, http.StatusNotFound, apierr.CodeOrganizationNotFound, errNoOrganization.Error())
			return
		}
		ctx := audit.WithActor(context.WithValue(r.Context(), userKey{}, u), u.ID)
		ctx = context.WithValue(ctx, orgActingKey{}, true)
		if inWorkspace {
			target, err := strconv.ParseInt(r.PathValue("target"), 10, 64)
			var in bool
			if err == nil {
				err = s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM organization_workspaces WHERE workspace_id = ? AND organization_id = ?)`,
					target, o.ID).Scan(&in)
			}
			if err != nil || !in {
				apierr.Write(w, http.StatusNotFound, apierr.CodeWorkspaceNotFound, "workspace not found")
				return
			}
			m, err := s.workspaceAsMembership(ctx, target)
			if err != nil {
				serverError(w, r, err)
				return
			}
			ctx = context.WithValue(ctx, membershipKey{}, m)
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Service) workspaceAsMembership(ctx context.Context, workspaceID int64) (Membership, error) {
	m := Membership{WorkspaceID: workspaceID, Role: RoleAdmin}
	err := s.db.QueryRowContext(ctx, `SELECT name, locale FROM workspaces WHERE id = ?`, workspaceID).Scan(&m.WorkspaceName, &m.Locale)
	return m, err
}

func (s *Service) organizationView(ctx context.Context, o Organization) (OrganizationView, error) {
	view := OrganizationView{Organization: o, Workspaces: []OrganizationWorkspaceView{}}
	rows, err := s.db.QueryContext(ctx, `SELECT w.id, w.name, (SELECT count(*) FROM memberships m WHERE m.workspace_id = w.id)
		FROM organization_workspaces ow JOIN workspaces w ON w.id = ow.workspace_id
		WHERE ow.organization_id = ? ORDER BY w.id`, o.ID)
	if err != nil {
		return OrganizationView{}, err
	}
	for rows.Next() {
		var w OrganizationWorkspaceView
		if err := rows.Scan(&w.ID, &w.Name, &w.Members); err != nil {
			_ = rows.Close()
			return OrganizationView{}, err
		}
		view.Workspaces = append(view.Workspaces, w)
	}
	return view, errors.Join(rows.Err(), rows.Close())
}

func (s *Service) handleOrganizationView(w http.ResponseWriter, r *http.Request) {
	u, _ := UserFrom(r.Context())
	o, _, err := organizationOfAdmin(r.Context(), s.db, u.ID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	view, err := s.organizationView(r.Context(), o)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Service) handleOrgMembers(w http.ResponseWriter, r *http.Request) {
	m, _ := MembershipFrom(r.Context())
	members, err := s.members(r.Context(), m.WorkspaceID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]Member{"members": members})
}
