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

var ErrNotFound = apierr.New(http.StatusNotFound, apierr.CodeAgentProfileNotFound, "agent profile not found")

const skillIDs = `(SELECT json_group_array(skill_id ORDER BY position) FROM agent_profile_skills WHERE profile_id = p.id)`

func CheckSelection(ctx context.Context, db *sql.DB, workspace, user, profile int64) error {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	return CheckSelectionTx(ctx, tx, workspace, user, profile)
}

func DraftSkillIDs(ctx context.Context, db *sql.DB, workspace, user, profile int64) ([]int64, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := CheckSelectionTx(ctx, tx, workspace, user, profile); err != nil {
		return nil, err
	}
	var mode, raw string
	if err := tx.QueryRowContext(ctx, `SELECT p.skills_mode, `+skillIDs+` FROM agent_profiles p WHERE p.id=?`, profile).Scan(&mode, &raw); err != nil {
		return nil, err
	}
	if mode == "all" {
		return nil, nil
	}
	var ids []int64
	err = json.Unmarshal([]byte(raw), &ids)
	return ids, err
}

func CheckSelectionTx(ctx context.Context, tx *sql.Tx, workspace, user, profile int64) error {
	if _, member, err := auth.MemberRole(ctx, tx, workspace, user); err != nil {
		return err
	} else if !member {
		return ErrNotFound
	}
	var space sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT p.space_id FROM agent_profiles p
 WHERE p.workspace_id=? AND p.id=? AND p.enabled=1 AND (p.scope!='user' OR p.user_id=?)
 AND (p.scope!='space' OR EXISTS (SELECT 1 FROM spaces s WHERE s.id=p.space_id
 AND s.workspace_id=p.workspace_id AND s.generation=p.space_generation AND s.kind='shared'))`, workspace, profile, user).Scan(&space)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if space.Valid {
		allowed, err := access.CanReadIn(ctx, tx, user, space.Int64)
		if err != nil {
			return err
		}
		if !allowed {
			return ErrNotFound
		}
	}
	return nil
}

func Capture(ctx context.Context, tx *sql.Tx, workspace, user, conversation, profile int64) error {
	if err := CheckSelectionTx(ctx, tx, workspace, user, profile); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO conversation_agents
 (conversation_id,profile_id,scope,space_id,name,title,icon,instructions,skills_mode,skill_ids)
 SELECT ?,p.id,p.scope,p.space_id,p.name,p.title,p.icon,p.instructions,p.skills_mode,`+skillIDs+`
 FROM agent_profiles p JOIN conversations c ON c.workspace_id=p.workspace_id
 WHERE p.id=? AND c.id=? AND c.owner_id=?`, conversation, profile, conversation, user)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}
