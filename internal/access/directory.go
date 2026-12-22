package access

import (
	"context"
	"database/sql"
	"errors"

	"taskto.ai/taskto/internal/audit"
)

type DirectoryOutcome string

const (
	DirectoryAdded   DirectoryOutcome = "added"
	DirectoryChanged DirectoryOutcome = "changed"
	DirectoryRemoved DirectoryOutcome = "removed"
	DirectoryKept    DirectoryOutcome = "kept"
	DirectorySkipped DirectoryOutcome = "skipped"
)

func (c *Checker) ApplyDirectorySpace(ctx context.Context, tx *sql.Tx, workspaceID, spaceID, userID int64, role Role, want bool) (DirectoryOutcome, error) {
	var current Role
	var source string
	err := tx.QueryRowContext(ctx, `SELECT role, source FROM space_members WHERE space_id = ? AND user_id = ?`, spaceID, userID).Scan(&current, &source)
	exists := !errors.Is(err, sql.ErrNoRows)
	if err != nil && exists {
		return "", err
	}
	switch {
	case exists && source != "scim":
		if want {
			return DirectorySkipped, nil
		}
		return DirectoryKept, nil
	case exists && !want:
		if _, err := tx.ExecContext(ctx, `DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, spaceID, userID); err != nil {
			return "", err
		}
		return DirectoryRemoved, audit.Record(ctx, tx, audit.Event{Workspace: workspaceID, Action: audit.SpaceMemberRemoved,
			TargetType: audit.TargetSpace, Target: spaceID, Details: audit.Details{"user_id": userID, "role": string(current)}})
	case exists && current != role:
		if _, err := tx.ExecContext(ctx, `UPDATE space_members SET role = ? WHERE space_id = ? AND user_id = ?`, role, spaceID, userID); err != nil {
			return "", err
		}
		return DirectoryChanged, audit.Record(ctx, tx, audit.Event{Workspace: workspaceID, Action: audit.SpaceMemberRoleChanged,
			TargetType: audit.TargetSpace, Target: spaceID, Details: audit.Details{"user_id": userID, "from": string(current), "to": string(role)}})
	case exists || !want:
		return DirectoryKept, nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO space_members (space_id, user_id, role, source) VALUES (?, ?, ?, 'scim')`, spaceID, userID, role); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM space_access_requests WHERE space_id = ? AND user_id = ?`, spaceID, userID); err != nil {
		return "", err
	}
	for _, h := range c.memberHooks {
		if err := h(ctx, tx, spaceID, userID); err != nil {
			return "", err
		}
	}
	return DirectoryAdded, audit.Record(ctx, tx, audit.Event{Workspace: workspaceID, Action: audit.SpaceMemberAdded,
		TargetType: audit.TargetSpace, Target: spaceID, Details: audit.Details{"user_id": userID, "role": string(role)}})
}

func (c *Checker) NotifyDirectoryRemoved(spaceID, userID int64) {
	for _, h := range c.removedHooks {
		h(spaceID, userID)
	}
}

func (c *Checker) ReplaySpaceRemovalTx(ctx context.Context, tx *sql.Tx, workspaceID, spaceID, generation, userID int64) (bool, bool, error) {
	res, err := tx.ExecContext(ctx, `DELETE FROM space_members WHERE space_id = ? AND user_id = ?
		AND EXISTS (SELECT 1 FROM spaces WHERE id = ? AND workspace_id = ? AND generation = ?)`,
		spaceID, userID, spaceID, workspaceID, generation)
	if err != nil {
		return false, false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return false, false, err
	}
	return true, true, nil
}
