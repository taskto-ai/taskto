package auth

import (
	"context"
	"database/sql"
	"errors"

	"taskto.ai/taskto/internal/audit"
)

type DirectoryRoleOutcome string

const (
	DirectoryRoleKept      DirectoryRoleOutcome = "kept"
	DirectoryRoleGranted   DirectoryRoleOutcome = "granted"
	DirectoryRoleWithdrawn DirectoryRoleOutcome = "withdrawn"
	DirectoryRoleSkipped   DirectoryRoleOutcome = "skipped"
	DirectoryRoleHeld      DirectoryRoleOutcome = "held"
	DirectoryRoleAbsent    DirectoryRoleOutcome = "absent"
)

func ApplyDirectoryRole(ctx context.Context, tx *sql.Tx, workspaceID, userID int64, wantAdmin bool) (DirectoryRoleOutcome, error) {
	var role Role
	var source string
	err := tx.QueryRowContext(ctx, `SELECT role, source FROM memberships WHERE workspace_id = ? AND user_id = ?`,
		workspaceID, userID).Scan(&role, &source)
	if errors.Is(err, sql.ErrNoRows) {
		return DirectoryRoleAbsent, nil
	}
	if err != nil {
		return "", err
	}
	if source != sourceSCIM {
		return DirectoryRoleSkipped, nil
	}
	var held bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM scim_role_holds WHERE workspace_id = ? AND user_id = ?)`,
		workspaceID, userID).Scan(&held); err != nil {
		return "", err
	}
	if held {
		return DirectoryRoleHeld, nil
	}
	var granted bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM scim_role_grants WHERE workspace_id = ? AND user_id = ?)`,
		workspaceID, userID).Scan(&granted); err != nil {
		return "", err
	}
	switch {
	case wantAdmin && !granted && role == RoleMember:
		if err := changeDirectoryRole(ctx, tx, workspaceID, userID, RoleMember, RoleAdmin); err != nil {
			return "", err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO scim_role_grants (workspace_id, user_id) VALUES (?, ?)`, workspaceID, userID)
		return DirectoryRoleGranted, err
	case !wantAdmin && granted:
		if _, err := tx.ExecContext(ctx, `DELETE FROM scim_role_grants WHERE workspace_id = ? AND user_id = ?`, workspaceID, userID); err != nil {
			return "", err
		}
		if role != RoleAdmin {
			return DirectoryRoleKept, nil
		}
		if err := checkNotLastAdmin(ctx, tx, workspaceID, userID); err != nil {
			return "", err
		}
		if err := changeDirectoryRole(ctx, tx, workspaceID, userID, RoleAdmin, RoleMember); err != nil {
			return "", err
		}
		return DirectoryRoleWithdrawn, nil
	}
	return DirectoryRoleKept, nil
}

func changeDirectoryRole(ctx context.Context, tx *sql.Tx, workspaceID, userID int64, from, to Role) error {
	if _, err := tx.ExecContext(ctx, `UPDATE memberships SET role = ? WHERE workspace_id = ? AND user_id = ?`, to, workspaceID, userID); err != nil {
		return err
	}
	return audit.Record(ctx, tx, audit.Event{Workspace: workspaceID, Action: audit.MemberRoleChanged,
		TargetType: audit.TargetUser, Target: userID, Details: audit.Details{"from": string(from), "to": string(to)}})
}

func (s *Service) RefuseDirectoryLastAdmin(ctx context.Context, workspaceID int64, err error) {
	if errors.Is(err, errLastAdmin) {
		audit.Log(ctx, s.db, audit.Event{Workspace: workspaceID, Action: audit.SCIMSyncRefused,
			Details: audit.Details{"reason": "last_admin"}})
	}
}

func (s *Service) OnDirectoryActivated(h MemberHook) {
	s.activatedHooks = append(s.activatedHooks, h)
}
