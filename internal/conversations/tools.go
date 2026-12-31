package conversations

import (
	"context"
	"database/sql"
	"errors"

	"taskto.ai/taskto/internal/suspension"
)

func (s *Service) SetCapabilities(issue func(conversation, agentConversation int64) string) {
	s.capability = issue
}

type Querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type Principal struct {
	Conversation      int64
	AgentConversation int64
	Workspace         int64
	User              int64
	Assistant         AssistantCLITurn
}

type AssistantCLITurn struct {
	CLI      string
	Token    int64
	Revision string
}

var ErrInactive = errors.New("this conversation can't use tools: it is archived, or its owner left the workspace or was disabled")

type sharedError struct{}

func (sharedError) Error() string {
	return "tools are off in a conversation that others can post in: it runs without the owner's tools, browser and CLI accounts"
}

func (sharedError) Is(target error) bool { return target == ErrInactive }

var ErrShared error = sharedError{}

func PrincipalOf(ctx context.Context, q Querier, id int64) (Principal, error) {
	return toolPrincipal(ctx, q, id, false)
}

func PrivatePrincipalOf(ctx context.Context, q Querier, id int64) (Principal, error) {
	return toolPrincipal(ctx, q, id, true)
}

var activeOwnerFrom = `FROM conversations c
		WHERE c.trashed_at IS NULL AND c.id = ? AND c.archived_at IS NULL
		AND ` + suspension.NotSuspendedSQL(`c.workspace_id`) + `
		AND EXISTS (SELECT 1 FROM memberships m JOIN users u ON u.id = m.user_id
		            WHERE m.workspace_id = c.workspace_id AND m.user_id = c.owner_id AND u.disabled_at IS NULL)`

func toolPrincipal(ctx context.Context, q Querier, id int64, private bool) (Principal, error) {
	p := Principal{Conversation: id}
	var shared bool
	err := q.QueryRowContext(ctx, `SELECT c.agent_id, c.workspace_id, c.owner_id,
			c.tools_held = 1 OR EXISTS (SELECT 1 FROM conversation_members cm WHERE cm.conversation_id = c.id AND (? OR cm.role = 'participant'))
		`+activeOwnerFrom,
		private, id).Scan(&p.AgentConversation, &p.Workspace, &p.User, &shared)
	if errors.Is(err, sql.ErrNoRows) {
		return Principal{}, ErrInactive
	}
	if err != nil {
		return Principal{}, err
	}
	if shared && private {
		return Principal{}, ErrInactive
	}
	if shared {
		return Principal{}, ErrShared
	}
	return p, nil
}

func Owns(ctx context.Context, q Querier, workspace, user, id int64) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversations c
		WHERE c.trashed_at IS NULL AND c.id = ? AND c.workspace_id = ? AND c.owner_id = ?
		AND `+suspension.NotSuspendedSQL(`c.workspace_id`)+`
		AND EXISTS (SELECT 1 FROM memberships m WHERE m.workspace_id = c.workspace_id AND m.user_id = c.owner_id))`,
		id, workspace, user).Scan(&ok)
	return ok, err
}
