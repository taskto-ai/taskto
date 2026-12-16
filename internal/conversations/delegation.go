package conversations

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/schedule"
)

func (s *Service) beginDelegation(ctx context.Context, p Principal, sub int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := privatePrincipal(ctx, tx, p); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO conversation_delegations(parent_id,submission) VALUES (?,?) ON CONFLICT DO NOTHING`, p.Conversation, sub); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) OpenChild(ctx context.Context, p Principal, r ChildRequest) (int64, error) {
	if s.childAccess == nil || strings.TrimSpace(r.Key) == "" {
		return 0, ErrInactive
	}
	unlock, err := s.lockChildQueue(ctx, p.Conversation)
	if err != nil {
		return 0, err
	}
	defer unlock()
	if err := privatePrincipal(ctx, s.db, p); err != nil {
		return 0, err
	}
	var sub int64
	err = s.db.QueryRowContext(ctx, `SELECT id,submission FROM conversation_delegations WHERE parent_id=? ORDER BY id DESC LIMIT 1`, p.Conversation).Scan(&r.delegation, &sub)
	if err != nil {
		return 0, ErrInactive
	}
	rt, err := s.startRuntime(ctx)
	if err != nil {
		return 0, err
	}
	state, err := rt.SubmissionStatus(ctx, sub)
	if err != nil || state.Status != "placed" || state.ConversationID != p.AgentConversation {
		return 0, ErrInactive
	}
	r.Key = strconv.FormatInt(r.delegation, 10) + "/" + r.Key
	if r.Space == 0 {
		if err := s.db.QueryRowContext(ctx, `SELECT id FROM spaces WHERE workspace_id=? AND owner_id=? AND kind='private'`, p.Workspace, p.User).Scan(&r.Space); err != nil {
			return 0, err
		}
	}
	return s.queueChild(ctx, p, r)
}

func (s *Service) finishDelegations(ctx context.Context, j schedule.Job) error {
	rows, err := s.db.QueryContext(ctx, `SELECT d.id,d.submission,c.agent_id FROM conversation_delegations d JOIN conversations c ON c.id=d.parent_id
 WHERE c.owner_id=? AND c.workspace_id=? AND d.closed=0 AND EXISTS (SELECT 1 FROM conversation_children WHERE delegation=d.id)`, j.UserID, j.WorkspaceID)
	if err != nil {
		return err
	}
	defer rows.Close()
	type pending struct{ id, sub, agent int64 }
	var groups []pending
	for rows.Next() {
		var g pending
		if err := rows.Scan(&g.id, &g.sub, &g.agent); err != nil {
			return err
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, g := range groups {
		rt, err := s.startRuntime(ctx)
		if err != nil {
			break
		}
		state, err := rt.SubmissionStatus(ctx, g.sub)
		if err != nil && !errors.Is(runtimeError(ctx, err), ErrGone) {
			continue
		}
		if err == nil && state.ConversationID == g.agent && (state.Status == "placed" || state.Status == "queued") {
			continue
		}
		if state.ConversationID != g.agent {
			state.Answer = 0
		}
		if err := s.underClaim(ctx, j, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "UPDATE conversation_delegations SET closed=1,answer_entry=? WHERE id=? AND closed=0", state.Answer, g.id)
			return err
		}); err != nil {
			return err
		}
	}
	return s.underClaim(ctx, j, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE conversation_delegations AS d SET joined=1 WHERE closed=1 AND joined=0
   AND parent_id IN (SELECT id FROM conversations WHERE owner_id=? AND workspace_id=?)
   AND EXISTS (SELECT 1 FROM conversation_children WHERE delegation=d.id)
   AND NOT EXISTS (SELECT 1 FROM conversation_children WHERE delegation=d.id AND `+childOpen+`)`, j.UserID, j.WorkspaceID)
		return err
	})
}

func (s *Service) childBusy(w http.ResponseWriter, r *http.Request, c Conversation) bool {
	if c.Origin == nil || c.Origin.Kind != "child" {
		return false
	}
	var active bool
	err := s.db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM conversation_children WHERE 'child:'||id=(SELECT origin FROM conversations WHERE id=?) AND (`+childOpen+` OR (disposition='' AND delegation IN (SELECT id FROM conversation_delegations WHERE joined=0))))
 OR EXISTS(SELECT 1 FROM conversation_child_aborts WHERE agent_id=?)`, c.ID, c.agentID).Scan(&active)
	if err != nil {
		serverError(w, r, err)
		return true
	}
	if active {
		apierr.Write(w, http.StatusConflict, apierr.CodeBadRequest, "this child is still managed by its parent")
	}
	return active
}

func (s *Service) allowDelegation(ctx context.Context, rt Runtime, c Conversation, p Principal, model agentrt.ModelRef) bool {
	if s.childAccess == nil || c.Role != RoleOwner || c.Origin != nil && c.Origin.Kind == "child" || isCLIProvider(model.Provider) || privatePrincipal(ctx, s.db, p) != nil {
		return false
	}
	busy, err := rt.Busy(ctx, c.agentID)
	return err == nil && !busy && strings.TrimSpace(model.Provider) != ""
}
