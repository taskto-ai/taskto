package agentpolicy

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/providers"
)

var ErrGroupNotFound = apierr.New(http.StatusNotFound, apierr.CodeSCIMGroupNotFound, "group not found")

type GroupModels struct {
	ID        int64    `json:"id"`
	Name      string   `json:"name"`
	Members   int      `json:"members"`
	Models    []string `json:"models" apitypes:"nonnull"`
	UpdatedAt *string  `json:"updated_at"`
}

type GroupList struct {
	Groups []GroupModels `json:"groups" apitypes:"nonnull"`
}

type GroupUpdate struct {
	Models *[]string `json:"models"`
}

func (u GroupUpdate) check() ([]string, error) {
	if u.Models == nil {
		return nil, &InvalidError{InvalidMissingField}
	}
	if len(*u.Models) > MaxModels {
		return nil, &InvalidError{InvalidTooManyModels}
	}
	for _, m := range *u.Models {
		if !providers.ValidModelID(m) {
			return nil, &InvalidError{InvalidModel}
		}
	}
	return sortedUnique(*u.Models), nil
}

func groupModels(ctx context.Context, q querier, workspace, user int64) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT l.models FROM scim_group_members m
		JOIN scim_groups g ON g.id = m.group_id
		JOIN agent_policy_group_models l ON l.group_id = g.id AND l.workspace_id = g.workspace_id
		JOIN memberships ms ON ms.workspace_id = g.workspace_id AND ms.user_id = m.user_id
		WHERE g.workspace_id = ? AND m.user_id = ?`, workspace, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var union []string
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var models []string
		if err := json.Unmarshal([]byte(raw), &models); err != nil {
			return nil, err
		}
		if len(models) == 0 {
			continue
		}
		if union == nil {
			union = []string{}
		}
		union = append(union, models...)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.Sort(union)
	return slices.Compact(union), nil
}

func (s *Service) Groups(ctx context.Context, workspace int64) (GroupList, error) {
	out := GroupList{Groups: []GroupModels{}}
	rows, err := s.db.QueryContext(ctx, `SELECT g.id, g.display_name, (SELECT count(*) FROM scim_group_members gm WHERE gm.group_id = g.id),
		l.models, l.updated_at
		FROM scim_groups g LEFT JOIN agent_policy_group_models l ON l.group_id = g.id AND l.workspace_id = g.workspace_id
		WHERE g.workspace_id = ? ORDER BY g.display_name, g.id`, workspace)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		g := GroupModels{Models: []string{}}
		var models, updated sql.NullString
		if err := rows.Scan(&g.ID, &g.Name, &g.Members, &models, &updated); err != nil {
			return out, err
		}
		if models.Valid {
			if err := json.Unmarshal([]byte(models.String), &g.Models); err != nil {
				return out, err
			}
			g.UpdatedAt = &updated.String
		}
		out.Groups = append(out.Groups, g)
	}
	return out, rows.Err()
}

func (s *Service) SetGroupModels(ctx context.Context, workspace, admin, group int64, in GroupUpdate) (GroupModels, bool, error) {
	models, err := in.check()
	if err != nil {
		return GroupModels{}, false, err
	}
	return s.writeGroupModels(ctx, workspace, admin, group, models)
}

func (s *Service) ClearGroupModels(ctx context.Context, workspace, admin, group int64) (GroupModels, bool, error) {
	return s.writeGroupModels(ctx, workspace, admin, group, nil)
}

func (s *Service) writeGroupModels(ctx context.Context, workspace, admin, group int64, models []string) (GroupModels, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return GroupModels{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := auth.EnsureActorEnabled(ctx, tx); err != nil {
		return GroupModels{}, false, err
	}
	if err := mustAdmin(ctx, tx, workspace, admin); err != nil {
		return GroupModels{}, false, err
	}
	var found int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM scim_groups WHERE id = ? AND workspace_id = ?`, group, workspace).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return GroupModels{}, false, ErrGroupNotFound
	}
	if err != nil {
		return GroupModels{}, false, err
	}
	var before sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT models FROM agent_policy_group_models WHERE group_id = ? AND workspace_id = ?`, group, workspace).Scan(&before)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return GroupModels{}, false, err
	}
	var current []string
	if before.Valid {
		if err := json.Unmarshal([]byte(before.String), &current); err != nil {
			return GroupModels{}, false, err
		}
	}
	changed := !slices.Equal(current, models) && (len(current) > 0 || len(models) > 0)
	out := GroupModels{ID: group, Models: []string{}}
	if len(models) > 0 {
		out.Models = models
	}
	if changed {
		at := s.now().UTC().Format(timeFormat)
		if len(models) == 0 {
			_, err = tx.ExecContext(ctx, `DELETE FROM agent_policy_group_models WHERE group_id = ?`, group)
		} else {
			var raw []byte
			if raw, err = json.Marshal(models); err != nil {
				return GroupModels{}, false, err
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO agent_policy_group_models (group_id, workspace_id, models, updated_by, updated_at) VALUES (?, ?, ?, ?, ?)
				ON CONFLICT (group_id) DO UPDATE SET models = excluded.models, updated_by = excluded.updated_by, updated_at = excluded.updated_at`,
				group, workspace, string(raw), admin, at)
		}
		if err != nil {
			return GroupModels{}, false, err
		}
		if err := audit.Record(ctx, tx, audit.Event{Workspace: workspace, Actor: admin, Action: audit.AgentPolicyGroupChanged,
			TargetType: audit.TargetSCIMGroup, Target: group,
			Details: audit.Details{"models": int64(len(models)), "cleared": len(models) == 0}}); err != nil {
			return GroupModels{}, false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return GroupModels{}, false, err
	}
	list, err := s.Groups(ctx, workspace)
	if err != nil {
		return GroupModels{}, false, err
	}
	for _, g := range list.Groups {
		if g.ID == group {
			return g, changed, nil
		}
	}
	return out, changed, nil
}
