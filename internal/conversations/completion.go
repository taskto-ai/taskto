package conversations

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
)

func (s *Service) handleCompletion(w http.ResponseWriter, r *http.Request) {
	c, ok := s.writable(w, r)
	if !ok {
		return
	}
	var req struct {
		Completed *bool  `json:"completed"`
		Version   *int64 `json:"completion_version"`
		UpdatedAt string `json:"updated_at"`
		CreatedAt string `json:"created_at"`
	}
	if !apierr.ReadJSON(w, r, &req, maxBody) {
		return
	}
	if req.Completed == nil || req.Version == nil || req.UpdatedAt == "" || req.CreatedAt == "" {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "completed, completion_version, created_at and updated_at are required")
		return
	}
	if c.UpdatedAt != req.UpdatedAt || c.CreatedAt != req.CreatedAt || c.CompletionSeq != *req.Version {
		apierr.Write(w, http.StatusConflict, apierr.CodeConversationMoved, "the conversation has changed")
		return
	}
	release, ok := s.changeSharing(w, r, c.ID)
	if !ok {
		return
	}
	defer release()
	unlock, ok := s.lock(r.Context(), c.ID)
	if !ok {
		return
	}
	defer unlock()
	if !s.stillReadable(w, r, c) || !s.stillWritable(w, r) {
		return
	}
	if *req.Completed && !s.confirmIdle(w, r, c) {
		return
	}
	var id int64
	err := s.db.QueryRowContext(r.Context(), `UPDATE conversations SET completed = ?1, completion_version = completion_version + 1
		WHERE id = ?2 AND workspace_id = ?3 AND owner_id = ?4 AND agent_id = ?5
		AND created_at = ?6 AND updated_at = ?7 AND completion_version = ?8 AND archived_at IS NULL
		AND EXISTS (SELECT 1 FROM memberships WHERE workspace_id = ?3 AND user_id = ?4)
		AND EXISTS (SELECT 1 FROM users WHERE id = ?4 AND disabled_at IS NULL)
		RETURNING id`, *req.Completed, c.ID, c.WorkspaceID, c.Owner.ID, c.agentID, req.CreatedAt, req.UpdatedAt, *req.Version).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		if s.stillReadable(w, r, c) {
			apierr.Write(w, http.StatusConflict, apierr.CodeConversationMoved, "the conversation has changed")
		}
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) confirmIdle(w http.ResponseWriter, r *http.Request, c Conversation) bool {
	rt, ok := s.runtime(w, r)
	if !ok {
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.listWait)
	defer cancel()
	busy, err := rt.Busy(ctx, c.agentID)
	if err := cmp.Or(err, ctx.Err()); err != nil {
		notReady(w, r, "the agent runtime did not say whether the conversation is active", err, "conversation", c.ID)
		return false
	}
	if !busy && s.questions != nil {
		questions, err := s.questions.Questions(ctx, c.Owner.ID, c.ID)
		if err := cmp.Or(err, ctx.Err()); err != nil {
			notReady(w, r, "the conversation's open questions could not be read", err, "conversation", c.ID)
			return false
		}
		busy = len(questions) > 0
	}
	if busy {
		apierr.Write(w, http.StatusConflict, apierr.CodeConversationBusy, "the conversation is still active")
		return false
	}
	return true
}
