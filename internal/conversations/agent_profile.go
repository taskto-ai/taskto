package conversations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

type ConversationAgent struct {
	ID      int64  `json:"id,omitempty"`
	Name    string `json:"name"`
	Title   string `json:"title"`
	Icon    string `json:"icon"`
	Scope   string `json:"scope"`
	SpaceID int64  `json:"space_id,omitempty"`
	*AgentGuidance
}

type AgentGuidance struct {
	Instructions string  `json:"instructions"`
	SkillsMode   string  `json:"skills_mode"`
	SkillIDs     []int64 `json:"skill_ids,omitzero"`
}

const ownerAgentBadge = `CASE WHEN c.owner_id = ?1 THEN (
	SELECT json_object('id', profile_id, 'name', name, 'title', title, 'icon', icon, 'scope', scope, 'space_id', space_id)
	FROM conversation_agents WHERE conversation_id = c.id
) END`

func (s *Service) AgentForOwner(ctx context.Context, user int64, c Conversation) (*ConversationAgent, error) {
	if c.Agent == nil || c.Role != RoleOwner || c.Owner.ID != user {
		return nil, nil
	}
	return agentSnapshot(ctx, s.db, Principal{Workspace: c.WorkspaceID, User: user, Conversation: c.ID, AgentConversation: c.agentID})
}

func agentSnapshot(ctx context.Context, q Querier, p Principal) (*ConversationAgent, error) {
	a := &ConversationAgent{AgentGuidance: &AgentGuidance{}}
	var ids string
	err := q.QueryRowContext(ctx, `SELECT coalesce(a.profile_id, 0), a.name, a.title, a.icon, a.scope, coalesce(a.space_id, 0),
		a.instructions, a.skills_mode, a.skill_ids
		FROM conversation_agents a JOIN conversations c ON c.id = a.conversation_id
		WHERE c.workspace_id = ? AND c.owner_id = ? AND c.id = ? AND c.agent_id = ? AND c.trashed_at IS NULL
		AND EXISTS (SELECT 1 FROM memberships m JOIN users u ON u.id = m.user_id
			WHERE m.workspace_id = c.workspace_id AND m.user_id = c.owner_id AND u.disabled_at IS NULL)`,
		p.Workspace, p.User, p.Conversation, p.AgentConversation).Scan(&a.ID, &a.Name, &a.Title, &a.Icon, &a.Scope, &a.SpaceID, &a.Instructions, &a.SkillsMode, &ids)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(ids), &a.SkillIDs); err != nil {
		return nil, err
	}
	return a, nil
}

func (s *Service) AgentForTurn(ctx context.Context, workspace, user, conversation int64) (*ConversationAgent, bool, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback() }()
	p, err := PrivatePrincipalOf(ctx, tx, conversation)
	if errors.Is(err, ErrInactive) {
		return nil, false, nil
	}
	if err != nil || p.Workspace != workspace || p.User != user {
		return nil, false, err
	}
	a, err := agentSnapshot(ctx, tx, p)
	return a, err == nil, err
}

func (s *Service) SelectedSkills(ctx context.Context, workspace, user, conversation int64) ([]int64, bool, error) {
	agent, private, err := s.AgentForTurn(ctx, workspace, user, conversation)
	if err != nil || !private || agent == nil || agent.SkillsMode == "all" {
		return nil, private, err
	}
	return agent.SkillIDs, true, nil
}

func inheritAgent(ctx context.Context, tx *sql.Tx, parent, child int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO conversation_agents
		(conversation_id, profile_id, scope, space_id, name, title, icon, instructions, skills_mode, skill_ids)
		SELECT c.id, a.profile_id, a.scope, a.space_id, a.name, a.title, a.icon, a.instructions, a.skills_mode, a.skill_ids
		FROM conversations c JOIN conversations p ON c.owner_id = p.owner_id AND c.workspace_id = p.workspace_id
		JOIN conversation_agents a ON a.conversation_id = p.id
		WHERE p.id = ? AND c.id = ? AND NOT EXISTS (SELECT 1 FROM conversation_members m WHERE m.conversation_id = p.id)`, parent, child)
	return err
}
