package auth

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/suspension"
)

type orgActingKey struct{}

var errOrgSelfGrant = errors.New("an org admin can't grant themselves access")

func orgActing(ctx context.Context) bool {
	acting, _ := ctx.Value(orgActingKey{}).(bool)
	return acting
}

type OrganizationMembers struct {
	Members []Member `json:"members" apitypes:"nonnull"`
}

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

func orgManagesWorkspace(ctx context.Context, q queryer, userID, workspaceID int64) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM organization_admins a
		JOIN organization_workspaces ow ON ow.organization_id = a.organization_id
		JOIN workspaces w ON w.id = ow.workspace_id AND w.is_setup = 0
		WHERE a.user_id = ? AND ow.workspace_id = ?)`, userID, workspaceID).Scan(&ok)
	return ok, err
}

func ensureActorMayManage(ctx context.Context, tx *sql.Tx, workspaceID int64) error {
	if err := EnsureActorEnabled(ctx, tx); err != nil {
		return err
	}
	if !orgActing(ctx) {
		return nil
	}
	ok, err := orgManagesWorkspace(ctx, tx, audit.ActorFrom(ctx), workspaceID)
	if err != nil {
		return err
	}
	if !ok {
		return errNoWorkspace
	}
	if suspended, err := suspension.Is(ctx, tx, workspaceID); err != nil {
		return err
	} else if suspended {
		return errWorkspaceSuspended
	}
	return nil
}

func refuseSelfRoleChange(ctx context.Context, userID int64) error {
	if orgActing(ctx) && userID == audit.ActorFrom(ctx) {
		return errOrgSelfGrant
	}
	return nil
}

func refuseOwnInvitation(ctx context.Context, tx *sql.Tx, email string) error {
	if !orgActing(ctx) {
		return nil
	}
	var own bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = ? AND lower(email) = lower(?))`,
		audit.ActorFrom(ctx), email).Scan(&own); err != nil {
		return err
	}
	if own {
		return errOrgSelfGrant
	}
	return nil
}

func (s *Service) checkOrgInvite(ctx context.Context, tx *sql.Tx, inv pendingInvite, userID int64) error {
	var byOrg bool
	var creator sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT by_org_admin, created_by FROM invites WHERE id = ?`, inv.id).Scan(&byOrg, &creator); err != nil {
		return err
	}
	if !byOrg {
		return nil
	}
	if !creator.Valid || creator.Int64 == userID {
		return errInviteInvalid
	}
	var ok bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM organization_admins a
		JOIN users u ON u.id = a.user_id AND u.disabled_at IS NULL
		JOIN organization_workspaces ow ON ow.organization_id = a.organization_id
		JOIN workspaces w ON w.id = ow.workspace_id AND w.is_setup = 0
		WHERE a.user_id = ? AND ow.workspace_id = ?)`, creator.Int64, inv.workspaceID).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return errInviteInvalid
	}
	return nil
}

func revokeOrgAdminInvites(ctx context.Context, tx *sql.Tx, creator, workspaceID int64) error {
	type revoked struct {
		id, workspaceID int64
		email, created  string
		role            Role
	}
	rows, err := tx.QueryContext(ctx, `DELETE FROM invites WHERE by_org_admin = 1 AND accepted_at IS NULL
		AND (created_by = ? OR workspace_id = ?)
		RETURNING id, workspace_id, email, role, created_at`, creator, workspaceID)
	if err != nil {
		return err
	}
	var all []revoked
	for rows.Next() {
		var r revoked
		if err := rows.Scan(&r.id, &r.workspaceID, &r.email, &r.role, &r.created); err != nil {
			_ = rows.Close()
			return err
		}
		all = append(all, r)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, r := range all {
		if err := audit.Record(ctx, tx, audit.Event{Workspace: r.workspaceID, Action: audit.InviteRevoked,
			TargetType: audit.TargetInvite, Target: r.id, TargetCreated: r.created,
			Details: audit.Details{"email": r.email, "role": string(r.role), "org_admin": true, "cascade": true}}); err != nil {
			return err
		}
	}
	return nil
}

func viaOrganization(ctx context.Context, d audit.Details) audit.Details {
	if orgActing(ctx) {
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
	mux.Handle("GET "+in+"/invites", s.requireOrgAdmin(true, http.HandlerFunc(s.handleOrgInvites)))
	mux.Handle("POST "+in+"/invites", s.requireOrgAdmin(true, http.HandlerFunc(s.handleCreateInvite)))
	mux.Handle("DELETE "+in+"/invites/{invite}", s.requireOrgAdmin(true, http.HandlerFunc(s.handleDeleteInvite)))
}

func (s *Service) requireOrgAdmin(inWorkspace bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, _, ok := s.authenticate(w, r)
		if !ok {
			return
		}
		_, admin, err := organizationOfAdmin(r.Context(), s.db, u.ID)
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
				in, err = orgManagesWorkspace(ctx, s.db, u.ID, target)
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

func organizationView(ctx context.Context, tx *sql.Tx, o Organization) (OrganizationView, error) {
	view := OrganizationView{Organization: o, Workspaces: []OrganizationWorkspaceView{}}
	rows, err := tx.QueryContext(ctx, `SELECT w.id, w.name, (SELECT count(*) FROM memberships m WHERE m.workspace_id = w.id)
		FROM organization_workspaces ow JOIN workspaces w ON w.id = ow.workspace_id AND w.is_setup = 0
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

func (s *Service) readAsOrgAdmin(ctx context.Context, workspaceID int64, fn func(tx *sql.Tx, o Organization) error) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := EnsureActorEnabled(ctx, tx); err != nil {
		return err
	}
	actor := audit.ActorFrom(ctx)
	o, admin, err := organizationOfAdmin(ctx, tx, actor)
	if err != nil {
		return err
	}
	if !admin {
		return errNoOrganization
	}
	if workspaceID != 0 {
		ok, err := orgManagesWorkspace(ctx, tx, actor, workspaceID)
		if err != nil {
			return err
		}
		if !ok {
			return errNoWorkspace
		}
	}
	return fn(tx, o)
}

func (s *Service) handleOrganizationView(w http.ResponseWriter, r *http.Request) {
	var view OrganizationView
	err := s.readAsOrgAdmin(r.Context(), 0, func(tx *sql.Tx, o Organization) (err error) {
		view, err = organizationView(r.Context(), tx, o)
		return err
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Service) handleOrgMembers(w http.ResponseWriter, r *http.Request) {
	m, _ := MembershipFrom(r.Context())
	reply := OrganizationMembers{}
	err := s.readAsOrgAdmin(r.Context(), m.WorkspaceID, func(tx *sql.Tx, _ Organization) (err error) {
		reply.Members, err = Roster(r.Context(), tx, m.WorkspaceID, RosterPage{})
		return err
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, reply)
}

func (s *Service) handleOrgInvites(w http.ResponseWriter, r *http.Request) {
	m, _ := MembershipFrom(r.Context())
	var invites []Invite
	err := s.readAsOrgAdmin(r.Context(), m.WorkspaceID, func(tx *sql.Tx, _ Organization) (err error) {
		invites, err = s.pendingInvites(r.Context(), tx, m.WorkspaceID)
		return err
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]Invite{"invites": invites})
}
