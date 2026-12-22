package auth

import (
	"context"
	"database/sql"
	"errors"

	"taskto.ai/taskto/internal/audit"
)

var (
	ErrHostNoWorkspace  = errors.New("no workspace has that id")
	ErrHostNoAccount    = errors.New("no account has that email address")
	ErrHostAlreadyAdmin = errors.New("that account is already an admin of that workspace")
)

func (s *Service) HostGrantAdmin(ctx context.Context, workspaceID int64, email string) (joined bool, err error) {
	email, ok := normalizeEmail(email)
	if !ok {
		return false, errors.New("invalid email address")
	}
	err = s.write(ctx, func(tx *sql.Tx) error {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM workspaces WHERE id = ?)`, workspaceID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrHostNoWorkspace
		}
		var id int64
		var disabled, deleting bool
		err := tx.QueryRowContext(ctx, `
			SELECT u.id, u.disabled_at IS NOT NULL, EXISTS (SELECT 1 FROM account_deletions d WHERE d.user_id = u.id)
			FROM users u WHERE u.email = ?`, email).Scan(&id, &disabled, &deleting)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return ErrHostNoAccount
		case err != nil:
			return err
		case deleting:
			return errDeletionPending
		case disabled:
			return errAccountDisabled
		}
		var role Role
		err = tx.QueryRowContext(ctx, `SELECT role FROM memberships WHERE workspace_id = ? AND user_id = ?`, workspaceID, id).Scan(&role)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if joined, err = s.addMember(ctx, tx, workspaceID, id, RoleAdmin, sourceManual); err != nil {
				return err
			}
		case err != nil:
			return err
		case role == RoleAdmin:
			return ErrHostAlreadyAdmin
		default:
			if _, err := tx.ExecContext(ctx, `UPDATE memberships SET role = ? WHERE workspace_id = ? AND user_id = ?`,
				RoleAdmin, workspaceID, id); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, audit.Event{Workspace: workspaceID, Action: audit.AdminGrantedByHost,
			TargetType: audit.TargetUser, Target: id, Details: audit.Details{"new_member": joined}})
	})
	return joined, err
}
