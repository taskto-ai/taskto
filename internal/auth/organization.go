package auth

import (
	"context"
	"database/sql"
	"errors"

	"taskto.ai/taskto/internal/audit"
)

var (
	errNoOrganization     = errors.New("this server has no organization")
	errOrganizationExists = errors.New("this server already has an organization")
	errNoWorkspace        = errors.New("workspace not found")
	errNoCandidate        = errors.New("member not found")
)

type Organization struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	CreatedAt string `json:"created_at"`
}

type OrganizationWorkspace struct {
	ID             int64  `json:"id"`
	Name           string `json:"name"`
	InOrganization bool   `json:"in_organization"`
}

type OrganizationAdmin struct {
	UserID    int64  `json:"user_id"`
	Name      string `json:"name"`
	Email     string `json:"email"`
	GrantedAt string `json:"granted_at"`
}

type OrganizationState struct {
	Organization *Organization           `json:"organization"`
	Defaults     *OrganizationDefaults   `json:"defaults"`
	Workspaces   []OrganizationWorkspace `json:"workspaces" apitypes:"nonnull"`
	Admins       []OrganizationAdmin     `json:"admins" apitypes:"nonnull"`
}

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func organizationOf(ctx context.Context, q queryer) (Organization, error) {
	var o Organization
	err := q.QueryRowContext(ctx, `SELECT id, name, created_at FROM organizations`).Scan(&o.ID, &o.Name, &o.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Organization{}, errNoOrganization
	}
	return o, err
}

func (s *Service) organizationState(ctx context.Context) (OrganizationState, error) {
	state := OrganizationState{Workspaces: []OrganizationWorkspace{}, Admins: []OrganizationAdmin{}}
	o, err := organizationOf(ctx, s.db)
	switch {
	case errors.Is(err, errNoOrganization):
		return state, nil
	case err != nil:
		return OrganizationState{}, err
	}
	state.Organization = &o
	defaults, err := organizationDefaultsOf(ctx, s.db, o.ID)
	if err != nil {
		return OrganizationState{}, err
	}
	state.Defaults = &defaults
	rows, err := s.db.QueryContext(ctx, `SELECT w.id, w.name, ow.workspace_id IS NOT NULL
		FROM workspaces w LEFT JOIN organization_workspaces ow ON ow.workspace_id = w.id AND ow.organization_id = ?
		ORDER BY w.id`, o.ID)
	if err != nil {
		return OrganizationState{}, err
	}
	for rows.Next() {
		var w OrganizationWorkspace
		if err := rows.Scan(&w.ID, &w.Name, &w.InOrganization); err != nil {
			_ = rows.Close()
			return OrganizationState{}, err
		}
		state.Workspaces = append(state.Workspaces, w)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return OrganizationState{}, err
	}
	admins, err := s.db.QueryContext(ctx, `SELECT u.id, u.name, u.email, a.granted_at
		FROM organization_admins a JOIN users u ON u.id = a.user_id
		WHERE a.organization_id = ? ORDER BY a.granted_at, u.id`, o.ID)
	if err != nil {
		return OrganizationState{}, err
	}
	for admins.Next() {
		var a OrganizationAdmin
		if err := admins.Scan(&a.UserID, &a.Name, &a.Email, &a.GrantedAt); err != nil {
			_ = admins.Close()
			return OrganizationState{}, err
		}
		state.Admins = append(state.Admins, a)
	}
	if err := errors.Join(admins.Err(), admins.Close()); err != nil {
		return OrganizationState{}, err
	}
	return state, nil
}

func (s *Service) asOperator(ctx context.Context, fn func(tx *sql.Tx, actor int64, setup int64) error) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := EnsureActorEnabled(ctx, tx); err != nil {
			return err
		}
		actor := audit.ActorFrom(ctx)
		if ok, err := isOperator(ctx, tx, actor); err != nil {
			return err
		} else if !ok {
			return errNotOperator
		}
		var setup int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM workspaces WHERE is_setup = 1`).Scan(&setup); err != nil {
			return err
		}
		return fn(tx, actor, setup)
	})
}

func (s *Service) createOrganization(ctx context.Context, name string) error {
	return s.asOperator(ctx, func(tx *sql.Tx, actor, setup int64) error {
		if _, err := organizationOf(ctx, tx); err == nil {
			return errOrganizationExists
		} else if !errors.Is(err, errNoOrganization) {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO organizations (name, created_at, created_by) VALUES (?, ?, ?)`,
			name, stamp(s.now()), actor)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Workspace: setup, Action: audit.OrganizationCreated,
			TargetType: audit.TargetOrganization, Target: id})
	})
}

func (s *Service) setWorkspaceInOrganization(ctx context.Context, workspaceID int64, in bool) error {
	return s.asOperator(ctx, func(tx *sql.Tx, actor, _ int64) error {
		o, err := organizationOf(ctx, tx)
		if err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM workspaces WHERE id = ?)`, workspaceID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return errNoWorkspace
		}
		var res sql.Result
		action := audit.OrganizationWorkspaceRemoved
		if in {
			action = audit.OrganizationWorkspaceAdded
			res, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO organization_workspaces (workspace_id, organization_id, added_at, added_by)
				VALUES (?, ?, ?, ?)`, workspaceID, o.ID, stamp(s.now()), actor)
		} else {
			res, err = tx.ExecContext(ctx, `DELETE FROM organization_workspaces WHERE workspace_id = ? AND organization_id = ?`,
				workspaceID, o.ID)
		}
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
		if !in {
			if err := revokeOrgAdminInvites(ctx, tx, 0, workspaceID); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, audit.Event{Workspace: workspaceID, Action: action,
			TargetType: audit.TargetOrganization, Target: o.ID})
	})
}

func (s *Service) grantOrganizationAdmin(ctx context.Context, email string) (OrganizationAdmin, bool, error) {
	var admin OrganizationAdmin
	var granted bool
	err := s.asOperator(ctx, func(tx *sql.Tx, actor, setup int64) error {
		o, err := organizationOf(ctx, tx)
		if err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, `SELECT u.id, u.name, u.email FROM users u
			WHERE u.email = ? AND u.disabled_at IS NULL
			AND EXISTS (SELECT 1 FROM memberships m JOIN organization_workspaces ow ON ow.workspace_id = m.workspace_id
			            WHERE m.user_id = u.id AND ow.organization_id = ?)`, email, o.ID).Scan(&admin.UserID, &admin.Name, &admin.Email)
		if errors.Is(err, sql.ErrNoRows) {
			return errNoCandidate
		}
		if err != nil {
			return err
		}
		admin.GrantedAt = stamp(s.now())
		res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO organization_admins (organization_id, user_id, granted_at, granted_by)
			VALUES (?, ?, ?, ?)`, o.ID, admin.UserID, admin.GrantedAt, actor)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return tx.QueryRowContext(ctx, `SELECT granted_at FROM organization_admins WHERE organization_id = ? AND user_id = ?`,
				o.ID, admin.UserID).Scan(&admin.GrantedAt)
		}
		granted = true
		return audit.Record(ctx, tx, audit.Event{Workspace: setup, Action: audit.OrganizationAdminGranted,
			TargetType: audit.TargetUser, Target: admin.UserID})
	})
	return admin, granted, err
}

func (s *Service) removeOrganizationAdmin(ctx context.Context, userID int64) error {
	return s.asOperator(ctx, func(tx *sql.Tx, _, setup int64) error {
		o, err := organizationOf(ctx, tx)
		if err != nil {
			return err
		}
		var userCreated string
		err = tx.QueryRowContext(ctx, `DELETE FROM organization_admins WHERE organization_id = ? AND user_id = ?
			RETURNING (SELECT created_at FROM users WHERE id = ?)`, o.ID, userID, userID).Scan(&userCreated)
		if errors.Is(err, sql.ErrNoRows) {
			return errNoCandidate
		}
		if err != nil {
			return err
		}
		if err := revokeOrgAdminInvites(ctx, tx, userID, 0); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Workspace: setup, Action: audit.OrganizationAdminRemoved,
			TargetType: audit.TargetUser, Target: userID, TargetCreated: userCreated})
	})
}
