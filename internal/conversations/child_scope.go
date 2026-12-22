package conversations

import (
	"context"
	"database/sql"
	"strings"

	"taskto.ai/taskto/internal/access"
)

type ChildScope struct {
	ID, Round, Space, Generation int64
	Folder                       string
	Principal                    Principal
}

func (s *Service) SetChildCapabilities(issue func(int64, int64, int64) string) {
	s.childCapability = issue
}

func (s *Service) ChildScope(ctx context.Context, id int64) (ChildScope, error) {
	var scope ChildScope
	if s.childAccess == nil {
		return scope, ErrInactive
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return scope, err
	}
	defer func() { _ = tx.Rollback() }()
	var parent Principal
	err = tx.QueryRowContext(ctx, `SELECT b.id,b.round,b.space_id,b.generation,b.target,b.parent_id,b.parent_agent,b.owner_id,b.workspace_id
 FROM conversation_children b JOIN conversations c ON c.origin='child:'||b.id WHERE c.id=? AND c.origin_kind='child' AND b.delegation IS NOT NULL
 AND b.state IN ('starting','running') AND b.waiting=0 AND b.question=''`, id).Scan(&scope.ID, &scope.Round, &scope.Space, &scope.Generation, &scope.Folder, &parent.Conversation, &parent.AgentConversation, &parent.User, &parent.Workspace)
	if err != nil {
		return scope, ErrInactive
	}
	r, err := s.familyMember(ctx, tx, parent, scope.ID)
	if err != nil || r.child.Conversation != id {
		return scope, ErrInactive
	}
	scope.Principal = r.child
	return scope, nil
}

func (v ChildScope) Allows(space int64, path string) bool {
	return v.Space == space && v.Folder != "" && strings.HasPrefix(path, v.Folder+"/") && access.CheckName(path) == nil
}

func (s *Service) RecordChildFile(ctx context.Context, v ChildScope, path string) error {
	if !v.Allows(v.Space, path) {
		return ErrInactive
	}
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO conversation_child_files(child,path) SELECT id,? FROM conversation_children WHERE id=? AND round=?`, path, v.ID, v.Round)
	return err
}
