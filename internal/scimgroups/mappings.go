package scimgroups

import (
	"context"
	"database/sql"
	"errors"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
)

type SpaceMapping struct {
	SpaceID  int64  `json:"space_id"`
	Name     string `json:"name"`
	Role     string `json:"role"`
	Archived bool   `json:"archived"`
}

type GroupMapping struct {
	ID      int64          `json:"id"`
	Name    string         `json:"name"`
	Members int            `json:"members"`
	Role    *string        `json:"role"`
	Spaces  []SpaceMapping `json:"spaces" apitypes:"nonnull"`
}

type Mappings struct {
	Groups []GroupMapping `json:"groups" apitypes:"nonnull"`
}

func (s *Service) Mappings(ctx context.Context, workspaceID int64) (Mappings, error) {
	out := Mappings{Groups: []GroupMapping{}}
	rows, err := s.db.QueryContext(ctx, `SELECT g.id, g.display_name, r.role,
		(SELECT count(*) FROM scim_group_members gm WHERE gm.group_id = g.id)
		FROM scim_groups g LEFT JOIN scim_group_roles r ON r.group_id = g.id
		WHERE g.workspace_id = ? ORDER BY g.display_name, g.id`, workspaceID)
	if err != nil {
		return out, err
	}
	index := map[int64]int{}
	for rows.Next() {
		g := GroupMapping{Spaces: []SpaceMapping{}}
		var role sql.NullString
		if err := rows.Scan(&g.ID, &g.Name, &role, &g.Members); err != nil {
			rows.Close()
			return out, err
		}
		if role.Valid {
			g.Role = &role.String
		}
		index[g.ID] = len(out.Groups)
		out.Groups = append(out.Groups, g)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return out, err
	}
	spaces, err := s.db.QueryContext(ctx, `SELECT gs.group_id, sp.id, sp.name, gs.role, sp.archived_at IS NOT NULL
		FROM scim_group_spaces gs
		JOIN scim_groups g ON g.id = gs.group_id
		JOIN spaces sp ON sp.id = gs.space_id AND sp.generation = gs.space_generation AND sp.workspace_id = g.workspace_id
		WHERE g.workspace_id = ? ORDER BY sp.name, sp.id`, workspaceID)
	if err != nil {
		return out, err
	}
	defer spaces.Close()
	for spaces.Next() {
		var group int64
		var m SpaceMapping
		if err := spaces.Scan(&group, &m.SpaceID, &m.Name, &m.Role, &m.Archived); err != nil {
			return out, err
		}
		i := index[group]
		out.Groups[i].Spaces = append(out.Groups[i].Spaces, m)
	}
	return out, spaces.Err()
}

func (s *Service) mapping(ctx context.Context, workspaceID, admin, group int64, change func(tx *sql.Tx) (kind, did string, err error)) error {
	var run applied
	err := s.write(ctx, func(tx *sql.Tx) error {
		if err := auth.EnsureActorEnabled(ctx, tx); err != nil {
			return err
		}
		if role, member, err := auth.MemberRole(ctx, tx, workspaceID, admin); err != nil {
			return err
		} else if !member || role != auth.RoleAdmin {
			return ErrNotAdmin
		}
		g, err := s.load(ctx, tx, workspaceID, group)
		if err != nil {
			return err
		}
		kind, did, err := change(tx)
		if err != nil || did == "" {
			return err
		}
		members := make([]int64, len(g.Members))
		for i, m := range g.Members {
			members[i] = m.ID
		}
		if err := s.reconcile(ctx, tx, workspaceID, group, members, &run); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Workspace: workspaceID, Action: audit.SCIMGroupMapped,
			TargetType: audit.TargetSCIMGroup, Target: group, Details: audit.Details{"kind": kind, "mapping": did}})
	})
	if err != nil {
		s.refused(ctx, workspaceID, err)
		return err
	}
	run.notify(s.spaces)
	return nil
}

func (s *Service) SetRole(ctx context.Context, workspaceID, admin, group int64, role auth.Role) error {
	if role != auth.RoleAdmin && role != auth.RoleMember {
		return ErrInvalid
	}
	return s.mapping(ctx, workspaceID, admin, group, func(tx *sql.Tx) (string, string, error) {
		res, err := tx.ExecContext(ctx, `INSERT INTO scim_group_roles (group_id, role) VALUES (?, ?)
			ON CONFLICT (group_id) DO UPDATE SET role = excluded.role WHERE role <> excluded.role`, group, role)
		return "role", did(res, err, "set"), err
	})
}

func (s *Service) ClearRole(ctx context.Context, workspaceID, admin, group int64) error {
	return s.mapping(ctx, workspaceID, admin, group, func(tx *sql.Tx) (string, string, error) {
		res, err := tx.ExecContext(ctx, `DELETE FROM scim_group_roles WHERE group_id = ?`, group)
		return "role", did(res, err, "removed"), err
	})
}

func (s *Service) SetSpace(ctx context.Context, workspaceID, admin, group, space int64, role access.Role) error {
	if role != access.RoleEditor && role != access.RoleViewer {
		return ErrInvalid
	}
	return s.mapping(ctx, workspaceID, admin, group, func(tx *sql.Tx) (string, string, error) {
		var generation int64
		err := tx.QueryRowContext(ctx, `SELECT generation FROM spaces WHERE id = ? AND workspace_id = ? AND kind = 'shared' AND archived_at IS NULL`,
			space, workspaceID).Scan(&generation)
		if errors.Is(err, sql.ErrNoRows) {
			return "space", "", ErrSpaceNotFound
		}
		if err != nil {
			return "space", "", err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO scim_group_spaces (group_id, space_id, space_generation, role) VALUES (?, ?, ?, ?)
			ON CONFLICT (group_id, space_id) DO UPDATE SET role = excluded.role, space_generation = excluded.space_generation
			WHERE role <> excluded.role OR space_generation <> excluded.space_generation`, group, space, generation, role)
		return "space", did(res, err, "set"), err
	})
}

func (s *Service) ClearSpace(ctx context.Context, workspaceID, admin, group, space int64) error {
	return s.mapping(ctx, workspaceID, admin, group, func(tx *sql.Tx) (string, string, error) {
		res, err := tx.ExecContext(ctx, `DELETE FROM scim_group_spaces WHERE group_id = ? AND space_id = ?`, group, space)
		return "space", did(res, err, "removed"), err
	})
}

func did(res sql.Result, err error, change string) string {
	if err != nil {
		return ""
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return ""
	}
	return change
}
