package agentprofiles

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

type Store struct {
	db     *sql.DB
	spaces *access.Checker
}

func New(db *sql.DB, spaces *access.Checker) *Store {
	return &Store{db: db, spaces: spaces}
}

type ProfileList struct {
	Agents []Profile `json:"agents" apitypes:"nonnull"`
}

type AvailableAgent struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Title       string `json:"title"`
	Icon        string `json:"icon"`
	Description string `json:"description"`
	Scope       Scope  `json:"scope"`
	SpaceID     *int64 `json:"space_id,omitempty"`
	SpaceName   string `json:"space_name,omitempty"`
}

type AvailableAgents struct {
	Agents []AvailableAgent `json:"agents" apitypes:"nonnull"`
}

const ownerWhere = `workspace_id = ? AND scope = ? AND user_id IS ? AND space_id IS ? AND space_generation IS ?`

func (o Owner) args() []any {
	var user, space, generation any
	switch o.Scope {
	case ScopeUser:
		user = o.UserID
	case ScopeSpace:
		space, generation = o.SpaceID, o.SpaceGeneration
	}
	return []any{o.WorkspaceID, o.Scope, user, space, generation}
}

func (s *Store) authorize(ctx context.Context, tx *sql.Tx, o Owner, actor int64) (bool, error) {
	role, member, err := auth.MemberRole(ctx, tx, o.WorkspaceID, actor)
	if err != nil {
		return false, err
	}
	if !member {
		return false, ErrNotFound
	}
	switch o.Scope {
	case ScopeUser:
		if o.UserID == actor {
			return true, nil
		}
	case ScopeWorkspace:
		return role == auth.RoleAdmin, nil
	case ScopeSpace:
		sp, err := s.spaces.CheckTx(ctx, tx, actor, o.SpaceID)
		if err != nil && !errors.Is(err, access.ErrNotFound) {
			return false, err
		}
		if err == nil && sp.WorkspaceID == o.WorkspaceID && sp.Kind == access.Shared && sp.Generation == o.SpaceGeneration {
			return sp.Access.Allows(access.Write), nil
		}
	}
	return false, ErrNotFound
}

const profileQuery = `SELECT id,scope,space_id,name,title,icon,description,instructions,skills_mode,` + skillIDs + `,enabled,updated_at FROM agent_profiles p WHERE ` + ownerWhere

func scan(row interface{ Scan(...any) error }) (Profile, error) {
	var p Profile
	var ids string
	err := row.Scan(&p.ID, &p.Scope, &p.SpaceID, &p.Name, &p.Title, &p.Icon, &p.Description, &p.Instructions, &p.SkillsMode, &ids, &p.Enabled, &p.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Profile{}, ErrNotFound
	}
	if err != nil {
		return Profile{}, err
	}
	err = json.Unmarshal([]byte(ids), &p.SkillIDs)
	return p, err
}

func (s *Store) List(ctx context.Context, o Owner, actor int64) ([]Profile, error) {
	var list []Profile
	err := s.spaces.Snapshot(ctx, func(_ *access.Checker, tx *sql.Tx) error {
		var err error
		list, err = s.ListTx(ctx, tx, o, actor)
		return err
	})
	return list, err
}

func (s *Store) ListTx(ctx context.Context, tx *sql.Tx, o Owner, actor int64) ([]Profile, error) {
	list := []Profile{}
	manages, err := s.authorize(ctx, tx, o, actor)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, profileQuery+` AND (enabled=1 OR ?) ORDER BY name,id`, append(o.args(), manages)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		p, err := scan(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

func readableSpaces(ctx context.Context, snap *access.Checker, workspace, user int64) (string, error) {
	readable, err := snap.Readable(ctx, user, workspace)
	if err != nil {
		return "", err
	}
	pairs := make([][2]int64, 0, len(readable))
	for _, sp := range readable {
		if sp.Kind == access.Shared && sp.Access.Allows(access.Read) {
			pairs = append(pairs, [2]int64{sp.ID, sp.Generation})
		}
	}
	b, err := json.Marshal(pairs)
	return string(b), err
}

func (s *Store) Available(ctx context.Context, workspace, user int64) ([]AvailableAgent, error) {
	list := []AvailableAgent{}
	err := s.spaces.Snapshot(ctx, func(snap *access.Checker, tx *sql.Tx) error {
		if _, member, err := auth.MemberRole(ctx, tx, workspace, user); err != nil || !member {
			return err
		}
		pairs, err := readableSpaces(ctx, snap, workspace, user)
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT p.id,p.name,p.title,p.icon,p.description,p.scope,p.space_id,coalesce(s.name,'')
 FROM agent_profiles p LEFT JOIN spaces s ON s.id=p.space_id AND s.generation=p.space_generation
 WHERE p.workspace_id=? AND p.enabled=1 AND (p.scope='workspace' OR p.user_id=? OR
 (p.space_id,p.space_generation) IN (SELECT j.value ->> 0, j.value ->> 1 FROM json_each(?) j))
 ORDER BY CASE p.scope WHEN 'user' THEN 0 WHEN 'space' THEN 1 ELSE 2 END,s.name,p.space_id,p.name,p.id`, workspace, user, pairs)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var a AvailableAgent
			if err := rows.Scan(&a.ID, &a.Name, &a.Title, &a.Icon, &a.Description, &a.Scope, &a.SpaceID, &a.SpaceName); err != nil {
				return err
			}
			list = append(list, a)
		}
		return rows.Err()
	})
	return list, err
}

func (s *Store) write(ctx context.Context, o Owner, actor int64, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	manages, err := s.authorize(ctx, tx, o, actor)
	if err != nil {
		return err
	}
	if !manages {
		if o.Scope == ScopeWorkspace {
			return apierr.New(http.StatusForbidden, apierr.CodeAdminOnly, "workspace admin required")
		}
		return apierr.New(http.StatusForbidden, apierr.CodeSpaceReadOnly, "space is read-only")
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}
