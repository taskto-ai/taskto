package agentprofiles

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
)

type Changes struct {
	Name         *string  `json:"name"`
	Title        *string  `json:"title"`
	Icon         *string  `json:"icon"`
	Description  *string  `json:"description"`
	Instructions *string  `json:"instructions"`
	SkillsMode   *string  `json:"skills_mode"`
	SkillIDs     *[]int64 `json:"skill_ids"`
	Enabled      *bool    `json:"enabled"`
}

func assign[T any](to *T, value *T) {
	if value != nil {
		*to = *value
	}
}

func (c Changes) apply(p *Profile) {
	assign(&p.Name, c.Name)
	assign(&p.Title, c.Title)
	assign(&p.Icon, c.Icon)
	assign(&p.Description, c.Description)
	assign(&p.Instructions, c.Instructions)
	assign(&p.SkillsMode, c.SkillsMode)
	assign(&p.SkillIDs, c.SkillIDs)
	assign(&p.Enabled, c.Enabled)
	if p.SkillsMode == "all" && c.SkillIDs == nil {
		p.SkillIDs = []int64{}
	}
	p.Name = strings.Trim(p.Name, " ")
	p.Title = strings.Trim(p.Title, " ")
	p.Description = strings.Trim(p.Description, " ")
}

func changed(before, after Profile) []string {
	return audit.Changed(map[string]bool{
		"name": before.Name != after.Name, "title": before.Title != after.Title, "icon": before.Icon != after.Icon,
		"description": before.Description != after.Description, "instructions": before.Instructions != after.Instructions,
		"skills_mode": before.SkillsMode != after.SkillsMode, "skill_ids": !slices.Equal(before.SkillIDs, after.SkillIDs),
		"enabled": before.Enabled != after.Enabled,
	})
}

func record(ctx context.Context, tx *sql.Tx, o Owner, actor int64, action, created string, p Profile, fields []string) error {
	if action == audit.AgentProfileUpdated && len(fields) == 0 {
		return nil
	}
	details := audit.Details{"scope": string(o.Scope)}
	if o.Scope != ScopeUser {
		details["name"] = p.Name
	}
	if len(fields) > 0 {
		details["fields"] = fields
	}
	return audit.Record(ctx, tx, audit.Event{Workspace: o.WorkspaceID, Actor: actor, Action: action, TargetType: audit.TargetAgentProfile, Target: p.ID, TargetCreated: created, Details: details})
}

func (s *Store) saveSkills(ctx context.Context, tx *sql.Tx, o Owner, actor int64, p Profile) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM agent_profile_skills WHERE profile_id=?", p.ID); err != nil {
		return err
	}
	if len(p.SkillIDs) == 0 {
		return nil
	}
	pairs, err := readableSpaces(ctx, s.spaces.On(tx), o.WorkspaceID, actor)
	if err != nil {
		return err
	}
	ids, err := json.Marshal(p.SkillIDs)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO agent_profile_skills(profile_id,skill_id,position)
 SELECT ?,s.id,j.key FROM json_each(?) j JOIN skills s ON s.id=j.value
 WHERE s.workspace_id=? AND s.enabled=1 AND (
 s.scope='workspace' OR (s.scope='user' AND ?='user' AND s.user_id=?) OR
 (s.scope='space' AND (?='user' OR (?='space' AND s.space_id=?)) AND
 (s.space_id,s.space_generation) IN (SELECT r.value ->> 0,r.value ->> 1 FROM json_each(?) r)))`,
		p.ID, string(ids), o.WorkspaceID, o.Scope, actor, o.Scope, o.Scope, o.SpaceID, pairs)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != int64(len(p.SkillIDs)) {
		return errSkills
	}
	return nil
}

func (s *Store) Create(ctx context.Context, o Owner, actor int64, c Changes) (Profile, error) {
	return s.save(ctx, o, actor, nil, c)
}

func (s *Store) Update(ctx context.Context, o Owner, actor, id int64, c Changes) (Profile, error) {
	return s.save(ctx, o, actor, &id, c)
}

func (s *Store) save(ctx context.Context, o Owner, actor int64, id *int64, c Changes) (Profile, error) {
	p := Profile{Scope: o.Scope, Enabled: true, Icon: "conversations", SkillsMode: "all", SkillIDs: []int64{}}
	if o.Scope == ScopeSpace {
		p.SpaceID = &o.SpaceID
	}
	err := s.write(ctx, o, actor, func(tx *sql.Tx) error {
		action := audit.AgentProfileCreated
		if id != nil {
			action = audit.AgentProfileUpdated
			current, err := scan(tx.QueryRowContext(ctx, profileQuery+" AND id=?", append(o.args(), *id)...))
			if err != nil {
				return err
			}
			if c == (Changes{}) {
				return apierr.New(http.StatusBadRequest, apierr.CodeBadRequest, "nothing to change")
			}
			p = current
		}
		before := p
		c.apply(&p)
		if err := validate(p); err != nil {
			return err
		}
		var fields []string
		var err error
		if id == nil {
			err = insert(ctx, tx, o, actor, &p)
		} else {
			fields = changed(before, p)
			err = tx.QueryRowContext(ctx, `UPDATE agent_profiles SET name=?,title=?,icon=?,description=?,instructions=?,skills_mode=?,enabled=?,
 updated_at=strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE id=? RETURNING updated_at`, p.Name, p.Title, p.Icon, p.Description, p.Instructions, p.SkillsMode, p.Enabled, p.ID).Scan(&p.UpdatedAt)
		}
		if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return apierr.New(http.StatusConflict, apierr.CodeAgentProfileNameTaken, "agent name already taken")
		}
		if err != nil {
			return err
		}
		if err := s.saveSkills(ctx, tx, o, actor, p); err != nil {
			return err
		}
		return record(ctx, tx, o, actor, action, "", p, fields)
	})
	if err != nil {
		return Profile{}, err
	}
	return p, nil
}

func insert(ctx context.Context, tx *sql.Tx, o Owner, actor int64, p *Profile) error {
	var count int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM agent_profiles WHERE "+ownerWhere, o.args()...).Scan(&count); err != nil {
		return err
	}
	if count >= MaxPerOwner {
		return apierr.New(http.StatusConflict, apierr.CodeTooManyAgentProfiles, "too many agents")
	}
	return tx.QueryRowContext(ctx, `INSERT INTO agent_profiles(workspace_id,scope,user_id,space_id,space_generation,
 name,title,icon,description,instructions,skills_mode,enabled,created_by) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?) RETURNING id,updated_at`,
		append(o.args(), p.Name, p.Title, p.Icon, p.Description, p.Instructions, p.SkillsMode, p.Enabled, actor)...).Scan(&p.ID, &p.UpdatedAt)
}

func (s *Store) Delete(ctx context.Context, o Owner, actor, id int64) error {
	return s.write(ctx, o, actor, func(tx *sql.Tx) error {
		p := Profile{ID: id}
		var created string
		err := tx.QueryRowContext(ctx, "DELETE FROM agent_profiles WHERE "+ownerWhere+" AND id=? RETURNING name,created_at", append(o.args(), id)...).Scan(&p.Name, &created)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return record(ctx, tx, o, actor, audit.AgentProfileRemoved, created, p, nil)
	})
}
