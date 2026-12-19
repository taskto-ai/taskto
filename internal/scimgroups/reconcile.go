package scimgroups

import (
	"context"
	"database/sql"
	"slices"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
)

type removal struct{ space, user int64 }

type applied struct {
	added, changed, removed    int
	roleGranted, roleWithdrawn int
	skippedManual              int
	gone                       []removal
}

func (a *applied) any() bool {
	return a.added+a.changed+a.removed+a.roleGranted+a.roleWithdrawn+a.skippedManual > 0
}

func (a *applied) notify(spaces *access.Checker) {
	for _, r := range a.gone {
		spaces.NotifyDirectoryRemoved(r.space, r.user)
	}
}

func (s *Service) reconcile(ctx context.Context, tx *sql.Tx, workspaceID, group int64, users []int64, run *applied) error {
	for _, u := range dedupe(users) {
		if err := s.reconcileUser(ctx, tx, workspaceID, u, run); err != nil {
			return err
		}
	}
	if !run.any() {
		return nil
	}
	return audit.Record(ctx, tx, audit.Event{Workspace: workspaceID, Action: audit.SCIMGroupApplied,
		TargetType: audit.TargetSCIMGroup, Target: group, Details: audit.Details{
			"added": run.added, "changed": run.changed, "removed": run.removed,
			"role_granted": run.roleGranted, "role_withdrawn": run.roleWithdrawn, "skipped_manual": run.skippedManual}})
}

func (s *Service) wantsAdmin(ctx context.Context, tx *sql.Tx, workspaceID, userID int64) (bool, error) {
	var admin bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM scim_group_members gm
		JOIN scim_groups g ON g.id = gm.group_id
		JOIN scim_group_roles r ON r.group_id = g.id
		WHERE g.workspace_id = ? AND gm.user_id = ? AND r.role = 'admin')`, workspaceID, userID).Scan(&admin)
	return admin, err
}

func (s *Service) wantedSpaces(ctx context.Context, tx *sql.Tx, workspaceID, userID int64) (map[int64]access.Role, error) {
	rows, err := tx.QueryContext(ctx, `SELECT gs.space_id, max(CASE gs.role WHEN 'editor' THEN 2 ELSE 1 END)
		FROM scim_group_members gm
		JOIN scim_groups g ON g.id = gm.group_id
		JOIN scim_group_spaces gs ON gs.group_id = g.id
		JOIN spaces sp ON sp.id = gs.space_id AND sp.generation = gs.space_generation
			AND sp.workspace_id = g.workspace_id AND sp.kind = 'shared' AND sp.archived_at IS NULL
		WHERE g.workspace_id = ? AND gm.user_id = ?
		GROUP BY gs.space_id`, workspaceID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	want := map[int64]access.Role{}
	for rows.Next() {
		var space int64
		var rank int
		if err := rows.Scan(&space, &rank); err != nil {
			return nil, err
		}
		want[space] = access.RoleViewer
		if rank == 2 {
			want[space] = access.RoleEditor
		}
	}
	return want, rows.Err()
}

func (s *Service) heldSpaces(ctx context.Context, tx *sql.Tx, workspaceID, userID int64) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT sm.space_id FROM space_members sm JOIN spaces sp ON sp.id = sm.space_id
		WHERE sp.workspace_id = ? AND sp.kind = 'shared' AND sp.archived_at IS NULL AND sm.user_id = ? AND sm.source = 'scim'`,
		workspaceID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var held []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		held = append(held, id)
	}
	return held, rows.Err()
}

func (s *Service) ReconcileActivated(ctx context.Context, tx *sql.Tx, workspaceID, userID int64) error {
	var run applied
	return s.reconcileUser(ctx, tx, workspaceID, userID, &run)
}

func otherFeed(ctx context.Context, tx *sql.Tx, workspaceID, userID int64) (bool, error) {
	var other bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM scim_users
		WHERE workspace_id = ? AND user_id = ? AND source <> 'scim')`, workspaceID, userID).Scan(&other)
	return other, err
}

func (s *Service) reconcileUser(ctx context.Context, tx *sql.Tx, workspaceID, userID int64, run *applied) error {
	if other, err := otherFeed(ctx, tx, workspaceID, userID); err != nil || other {
		return err
	}
	admin, err := s.wantsAdmin(ctx, tx, workspaceID, userID)
	if err != nil {
		return err
	}
	want, err := s.wantedSpaces(ctx, tx, workspaceID, userID)
	if err != nil {
		return err
	}
	outcome, err := auth.ApplyDirectoryRole(ctx, tx, workspaceID, userID, admin)
	if err != nil {
		return err
	}
	switch outcome {
	case auth.DirectoryRoleAbsent:
		return nil
	case auth.DirectoryRoleHeld:
		if admin {
			run.skippedManual++
		}
	case auth.DirectoryRoleGranted:
		run.roleGranted++
	case auth.DirectoryRoleWithdrawn:
		run.roleWithdrawn++
	case auth.DirectoryRoleSkipped:
		if admin || len(want) > 0 {
			run.skippedManual++
		}
		return nil
	}
	held, err := s.heldSpaces(ctx, tx, workspaceID, userID)
	if err != nil {
		return err
	}
	spaces := held
	for id := range want {
		if !slices.Contains(spaces, id) {
			spaces = append(spaces, id)
		}
	}
	slices.Sort(spaces)
	for _, id := range spaces {
		role, wanted := want[id]
		got, err := s.spaces.ApplyDirectorySpace(ctx, tx, workspaceID, id, userID, role, wanted)
		if err != nil {
			return err
		}
		switch got {
		case access.DirectoryAdded:
			run.added++
		case access.DirectoryChanged:
			run.changed++
		case access.DirectoryRemoved:
			run.removed++
			run.gone = append(run.gone, removal{space: id, user: userID})
		case access.DirectorySkipped:
			run.skippedManual++
		}
	}
	return nil
}
